package com.sandvault.gallery

import android.Manifest
import android.app.NotificationManager
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import android.provider.MediaStore
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import androidx.work.BackoffPolicy
import androidx.work.Constraints
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.ExistingWorkPolicy
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequest
import androidx.work.PeriodicWorkRequest
import androidx.work.WorkManager
import androidx.work.Worker
import androidx.work.WorkerParameters
import com.sandvault.gallery.core.BackupRules
import com.sandvault.gallery.core.BackupRun
import com.sandvault.gallery.core.VaultClient
import com.sandvault.gallery.core.VaultException
import java.io.IOException
import java.util.TimeZone
import java.util.concurrent.TimeUnit

/**
 * One slice of the backup. WorkManager starts it when the conditions the
 * owner set hold — a network, Wi-Fi, a charger — and stops it after about ten
 * minutes; a slice that was stopped with files still waiting asks to be run
 * again, and the next one carries on from the ledger.
 */
class BackupWorker(context: Context, params: WorkerParameters) : Worker(context, params) {
    override fun doWork(): Result {
        val config = Config(applicationContext)
        val rules = config.rules
        val origin = config.origin
        val password = config.password
        if (!rules.enabled || origin == null || password == null || !canReadMedia(applicationContext)) {
            return Result.success()
        }

        val client = VaultClient(origin)
        val ledger = config.loadLedger()
        val tz = TimeZone.getDefault().getOffset(System.currentTimeMillis()) / 60_000
        val run = BackupRun(
            source = DeviceMedia(applicationContext),
            target = client,
            ledger = ledger,
            rules = rules,
            tzMinutes = tz,
            saved = { config.saveLedger(it) },
            progress = { done, total, name ->
                config.progress = "$done/$total/$name"
                notifyProgress(done + 1, total)
            },
            shouldStop = { isStopped },
        )

        return try {
            client.unlock(password)
            val report = run.run()
            config.lastError = report.error
            when {
                report.remaining > 0 || (report.failed > 0 && report.uploaded > 0) -> Result.retry()
                else -> Result.success()
            }
        } catch (e: VaultException) {
            config.lastError = e.message
            // A wrong password will be wrong next time too; anything else may mend.
            if (e.code == "WRONG_PASSWORD" || e.code == "NOT_SET_UP") Result.failure() else Result.retry()
        } catch (e: IOException) {
            config.lastError = e.message
            Result.retry()
        } finally {
            config.progress = null
            notifications().cancel(NOTIFICATION)
            // A content trigger fires once; watch for the next picture.
            watchForNewMedia(applicationContext, config.rules)
        }
    }

    private fun notifications() = applicationContext.getSystemService(NotificationManager::class.java)

    private fun notifyProgress(n: Int, total: Int) {
        if (Build.VERSION.SDK_INT >= 33 &&
            ContextCompat.checkSelfPermission(applicationContext, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            return
        }
        val notification = NotificationCompat.Builder(applicationContext, GalleryApp.BACKUP_CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_backup)
            .setContentTitle(applicationContext.getString(R.string.backup_notification, n, total))
            .setProgress(total, n, false)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setPriority(NotificationCompat.PRIORITY_LOW)
            .build()
        notifications().notify(NOTIFICATION, notification)
    }

    companion object {
        private const val NOTIFICATION = 1
        private const val PERIODIC = "backup-periodic"
        private const val ON_NEW_MEDIA = "backup-new-media"
        private const val RUN = "backup-run"

        fun canReadMedia(context: Context): Boolean {
            fun has(permission: String) =
                ContextCompat.checkSelfPermission(context, permission) == PackageManager.PERMISSION_GRANTED
            return when {
                Build.VERSION.SDK_INT >= 34 ->
                    has(Manifest.permission.READ_MEDIA_IMAGES) || has(Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED)
                Build.VERSION.SDK_INT >= 33 -> has(Manifest.permission.READ_MEDIA_IMAGES)
                else -> has(Manifest.permission.READ_EXTERNAL_STORAGE)
            }
        }

        private fun constraints(rules: BackupRules): Constraints.Builder = Constraints.Builder()
            .setRequiredNetworkType(if (rules.wifiOnly) NetworkType.UNMETERED else NetworkType.CONNECTED)
            .setRequiresCharging(rules.chargingOnly)

        /**
         * Puts the backup on, or takes it off, to match the rules: a pass
         * every few hours in case anything was missed, and one whenever the
         * camera — or anything else — adds a picture.
         */
        fun schedule(context: Context, rules: BackupRules) {
            val work = WorkManager.getInstance(context)
            if (!rules.enabled) {
                work.cancelUniqueWork(PERIODIC)
                work.cancelUniqueWork(ON_NEW_MEDIA)
                work.cancelUniqueWork(RUN)
                return
            }
            val periodic = PeriodicWorkRequest.Builder(BackupWorker::class.java, 6, TimeUnit.HOURS)
                .setConstraints(constraints(rules).build())
                .setBackoffCriteria(BackoffPolicy.EXPONENTIAL, 30, TimeUnit.SECONDS)
                .build()
            work.enqueueUniquePeriodicWork(PERIODIC, ExistingPeriodicWorkPolicy.UPDATE, periodic)
            watchForNewMedia(context, rules)
        }

        /**
         * Arms the watch for new pictures. The watch is its own small piece
         * of work ([NewMediaWorker]) under its own name, so that arming it
         * again — which replaces it — never cancels a backup that is running.
         */
        fun watchForNewMedia(context: Context, rules: BackupRules) {
            if (!rules.enabled) return
            val request = OneTimeWorkRequest.Builder(NewMediaWorker::class.java)
                .setConstraints(
                    Constraints.Builder()
                        .addContentUriTrigger(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, true)
                        .addContentUriTrigger(MediaStore.Video.Media.EXTERNAL_CONTENT_URI, true)
                        // A burst of shots is one run, not one each.
                        .setTriggerContentUpdateDelay(10, TimeUnit.SECONDS)
                        .setTriggerContentMaxDelay(2, TimeUnit.MINUTES)
                        .build(),
                )
                .build()
            WorkManager.getInstance(context).enqueueUniqueWork(ON_NEW_MEDIA, ExistingWorkPolicy.REPLACE, request)
        }

        /**
         * Queues a run under the owner's conditions. If one is running, this
         * one follows it, so a picture taken mid-run is not left for later.
         */
        fun runWhenAllowed(context: Context, rules: BackupRules) {
            val request = OneTimeWorkRequest.Builder(BackupWorker::class.java)
                .setConstraints(constraints(rules).build())
                .setBackoffCriteria(BackoffPolicy.EXPONENTIAL, 30, TimeUnit.SECONDS)
                .build()
            WorkManager.getInstance(context).enqueueUniqueWork(RUN, ExistingWorkPolicy.APPEND_OR_REPLACE, request)
        }

        /** A run asked for by hand: it needs a network, and nothing else. */
        fun runNow(context: Context) {
            val request = OneTimeWorkRequest.Builder(BackupWorker::class.java)
                .setConstraints(Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build())
                .setBackoffCriteria(BackoffPolicy.EXPONENTIAL, 30, TimeUnit.SECONDS)
                .build()
            WorkManager.getInstance(context).enqueueUniqueWork(RUN, ExistingWorkPolicy.REPLACE, request)
        }
    }
}

/**
 * Wakes when the phone's media index gains a picture or a film, and queues a
 * backup. It does no backing up itself; see [BackupWorker.watchForNewMedia].
 */
class NewMediaWorker(context: Context, params: WorkerParameters) : Worker(context, params) {
    override fun doWork(): Result {
        val rules = Config(applicationContext).rules
        if (rules.enabled) BackupWorker.runWhenAllowed(applicationContext, rules)
        return Result.success()
    }
}
