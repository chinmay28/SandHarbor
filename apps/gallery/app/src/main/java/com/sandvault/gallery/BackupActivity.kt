package com.sandvault.gallery

import android.Manifest
import android.content.SharedPreferences
import android.os.Build
import android.os.Bundle
import android.view.View
import android.widget.Button
import android.widget.LinearLayout
import android.widget.TextView
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import com.google.android.material.checkbox.MaterialCheckBox
import com.google.android.material.materialswitch.MaterialSwitch
import com.sandvault.gallery.core.BackupRules
import kotlin.concurrent.thread

/**
 * What to back up from this phone, and when. Every change takes effect as it
 * is made: the rules are saved and the schedule is set to match.
 */
class BackupActivity : AppCompatActivity() {
    private lateinit var config: Config
    private lateinit var status: TextView
    private lateinit var error: TextView
    private lateinit var permission: View
    private lateinit var enabled: MaterialSwitch
    private lateinit var wifi: MaterialSwitch
    private lateinit var charging: MaterialSwitch
    private lateinit var videos: MaterialSwitch
    private lateinit var folders: LinearLayout
    private var binding = false

    private val askPermission = registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        refresh()
        if (BackupWorker.canReadMedia(this) && config.rules.enabled) BackupWorker.runNow(this)
    }

    private val watcher = SharedPreferences.OnSharedPreferenceChangeListener { _, key ->
        if (key == Config.PROGRESS || key == Config.LAST_ERROR) runOnUiThread { showStatus() }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        config = Config(this)
        setContentView(R.layout.activity_backup)
        findViewById<View>(R.id.root).fitSystemBars()
        status = findViewById(R.id.status)
        error = findViewById(R.id.error)
        permission = findViewById(R.id.permission)
        enabled = findViewById(R.id.enabled)
        wifi = findViewById(R.id.wifi)
        charging = findViewById(R.id.charging)
        videos = findViewById(R.id.videos)
        folders = findViewById(R.id.folders)

        for (toggle in listOf(enabled, wifi, charging, videos)) {
            toggle.setOnCheckedChangeListener { _, _ -> if (!binding) save() }
        }
        findViewById<TextView>(R.id.version).text = getString(R.string.setup_version, BuildConfig.VERSION_NAME)
        findViewById<Button>(R.id.grant).setOnClickListener { requestAccess() }
        findViewById<Button>(R.id.now).setOnClickListener {
            if (!BackupWorker.canReadMedia(this)) requestAccess() else BackupWorker.runNow(this)
        }
    }

    override fun onStart() {
        super.onStart()
        config.prefs.registerOnSharedPreferenceChangeListener(watcher)
        refresh()
    }

    override fun onStop() {
        config.prefs.unregisterOnSharedPreferenceChangeListener(watcher)
        super.onStop()
    }

    private fun refresh() {
        val rules = config.rules
        binding = true
        enabled.isChecked = rules.enabled
        wifi.isChecked = rules.wifiOnly
        charging.isChecked = rules.chargingOnly
        videos.isChecked = rules.videos
        binding = false
        permission.visibility = if (BackupWorker.canReadMedia(this)) View.GONE else View.VISIBLE
        showStatus()
        showFolders()
    }

    private fun save(chosen: Set<String> = config.rules.folders) {
        val rules = BackupRules(enabled.isChecked, wifi.isChecked, charging.isChecked, videos.isChecked, chosen)
        val turnedOn = rules.enabled && !config.rules.enabled
        config.rules = rules
        BackupWorker.schedule(this, rules)
        if (turnedOn) {
            if (BackupWorker.canReadMedia(this)) BackupWorker.runWhenAllowed(this, rules) else requestAccess()
        }
        showStatus()
    }

    private fun requestAccess() {
        val wanted = when {
            Build.VERSION.SDK_INT >= 34 -> arrayOf(
                Manifest.permission.READ_MEDIA_IMAGES,
                Manifest.permission.READ_MEDIA_VIDEO,
                Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED,
                Manifest.permission.POST_NOTIFICATIONS,
            )
            Build.VERSION.SDK_INT >= 33 -> arrayOf(
                Manifest.permission.READ_MEDIA_IMAGES,
                Manifest.permission.READ_MEDIA_VIDEO,
                Manifest.permission.POST_NOTIFICATIONS,
            )
            else -> arrayOf(Manifest.permission.READ_EXTERNAL_STORAGE)
        }
        askPermission.launch(wanted)
    }

    /** The phone's albums, each with a tick. Read off the main thread: a big library is slow to list. */
    private fun showFolders() {
        if (!BackupWorker.canReadMedia(this)) {
            folders.removeAllViews()
            return
        }
        thread(name = "folders") {
            val found = DeviceMedia(this).folders()
            runOnUiThread {
                if (isDestroyed) return@runOnUiThread
                folders.removeAllViews()
                if (found.isEmpty()) {
                    folders.addView(TextView(this).apply { setText(R.string.backup_no_folders) })
                    return@runOnUiThread
                }
                val chosen = config.rules.folders
                for ((name, count) in found) {
                    val box = MaterialCheckBox(this)
                    box.text = getString(R.string.backup_folder_count, name.ifEmpty { "/" }, count)
                    box.minHeight = (48 * resources.displayMetrics.density).toInt()
                    box.isChecked = name in chosen
                    box.setOnCheckedChangeListener { _, on ->
                        val now = config.rules.folders
                        save(if (on) now + name else now - name)
                    }
                    folders.addView(box)
                }
            }
        }
    }

    private fun showStatus() {
        val rules = config.rules
        val progress = config.progress?.split("/", limit = 3)
        val problem = config.lastError
        error.text = problem?.let { getString(R.string.backup_status_error, it) }
        error.visibility = if (problem.isNullOrEmpty()) View.GONE else View.VISIBLE
        when {
            progress != null && progress.size == 3 -> status.text = getString(
                R.string.backup_status_running, (progress[0].toIntOrNull() ?: 0) + 1, progress[1].toIntOrNull() ?: 0, progress[2],
            )
            !rules.enabled -> status.setText(R.string.backup_status_off)
            !BackupWorker.canReadMedia(this) -> status.text = ""
            else -> thread(name = "status") {
                val ledger = config.loadLedger()
                val waiting = DeviceMedia(this).items().count { rules.wants(it) && it !in ledger }
                runOnUiThread {
                    if (isDestroyed) return@runOnUiThread
                    status.text = if (waiting == 0) getString(R.string.backup_status_done, ledger.size)
                    else getString(R.string.backup_status_idle, ledger.size, waiting)
                }
            }
        }
    }
}
