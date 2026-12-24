package com.sandvault.gallery

import android.annotation.SuppressLint
import android.app.DownloadManager
import android.content.Intent
import android.net.Uri
import android.os.Bundle
import android.os.Environment
import android.view.View
import android.webkit.CookieManager
import android.webkit.JavascriptInterface
import android.webkit.URLUtil
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.Button
import android.widget.TextView
import android.widget.Toast
import androidx.activity.OnBackPressedCallback
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import com.sandvault.gallery.core.ServerAddress
import com.sandvault.gallery.core.VaultClient
import com.sandvault.gallery.core.VaultException
import java.io.IOException
import kotlin.concurrent.thread

/**
 * The gallery itself: the page the vault serves at /gallery/, in a WebView
 * that shares one session with the backup.
 *
 * The app opens the session — it holds the password, so nobody types it
 * twice — and hands the page the session's cookie. The page is given a small
 * bridge, [Bridge], to reach the one screen that is the phone's own: backup.
 */
class MainActivity : AppCompatActivity() {
    private lateinit var config: Config
    private lateinit var web: WebView
    private lateinit var notice: View
    private lateinit var message: TextView
    private lateinit var retry: Button
    private lateinit var change: Button
    private var loaded = false
    private var pendingFiles: ValueCallback<Array<Uri>>? = null

    private val pickFiles = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        pendingFiles?.onReceiveValue(WebChromeClient.FileChooserParams.parseResult(result.resultCode, result.data))
        pendingFiles = null
    }

    @SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        config = Config(this)
        if (!config.connected) {
            startActivity(Intent(this, SetupActivity::class.java))
            finish()
            return
        }
        setContentView(R.layout.activity_main)
        findViewById<View>(R.id.root).fitSystemBars()
        web = findViewById(R.id.web)
        notice = findViewById(R.id.notice)
        message = findViewById(R.id.message)
        retry = findViewById(R.id.retry)
        change = findViewById(R.id.change)
        retry.setOnClickListener { connect() }
        change.setOnClickListener { changeVault() }

        web.settings.javaScriptEnabled = true
        web.settings.domStorageEnabled = true
        web.setBackgroundColor(getColor(R.color.sand_bg))
        web.addJavascriptInterface(Bridge(), "SandGalleryApp")
        web.webViewClient = object : WebViewClient() {
            // The page holds the session and the bridge: anything that is not
            // the vault's own goes to the browser instead.
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                val url = request.url.toString()
                if (ServerAddress.isOwn(url, config.origin)) return false
                runCatching { startActivity(Intent(Intent.ACTION_VIEW, request.url)) }
                return true
            }

            override fun onPageFinished(view: WebView, url: String) {
                if (loaded) {
                    web.visibility = View.VISIBLE
                    notice.visibility = View.GONE
                }
            }

            override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
                if (!request.isForMainFrame) return
                loaded = false
                fail(getString(R.string.cannot_reach, config.origin), offerChange = true)
            }
        }
        web.webChromeClient = object : WebChromeClient() {
            // The page's own Upload button: Android's picker, any number of files.
            override fun onShowFileChooser(
                view: WebView,
                callback: ValueCallback<Array<Uri>>,
                params: FileChooserParams,
            ): Boolean {
                pendingFiles?.onReceiveValue(null)
                pendingFiles = callback
                return try {
                    pickFiles.launch(params.createIntent().putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true))
                    true
                } catch (e: RuntimeException) {
                    pendingFiles = null
                    false
                }
            }
        }
        // "Save" in the viewer: the original, into Downloads, with the session.
        web.setDownloadListener { url, userAgent, disposition, mime, _ ->
            if (!ServerAddress.isOwn(url, config.origin)) return@setDownloadListener
            val name = URLUtil.guessFileName(url, disposition, mime)
            val request = DownloadManager.Request(Uri.parse(url))
                .addRequestHeader("Cookie", CookieManager.getInstance().getCookie(url).orEmpty())
                .addRequestHeader("User-Agent", userAgent)
                .setMimeType(mime)
                .setTitle(name)
                .setNotificationVisibility(DownloadManager.Request.VISIBILITY_VISIBLE_NOTIFY_COMPLETED)
                .setDestinationInExternalPublicDir(Environment.DIRECTORY_DOWNLOADS, name)
            getSystemService(DownloadManager::class.java).enqueue(request)
            Toast.makeText(this, getString(R.string.saving, name), Toast.LENGTH_SHORT).show()
        }

        onBackPressedDispatcher.addCallback(this, object : OnBackPressedCallback(true) {
            override fun handleOnBackPressed() {
                if (web.canGoBack()) web.goBack() else finish()
            }
        })

        connect()
    }

    override fun onResume() {
        super.onResume()
        // The vault locks itself after a while idle. Coming back to the app
        // opens it again rather than showing the page's password screen.
        if (loaded) reopenIfLocked()
    }

    /** Opens a session and shows the page in it. */
    private fun connect() {
        val origin = config.origin ?: return
        val password = config.password
        if (password == null) {
            // The keystore's key has gone (a restore to another phone).
            changeVault()
            return
        }
        notice.visibility = View.VISIBLE
        web.visibility = View.INVISIBLE
        retry.visibility = View.GONE
        change.visibility = View.GONE
        message.text = getString(R.string.connecting, origin)

        thread(name = "connect") {
            val client = VaultClient(origin)
            val problem: Pair<String, Boolean>? = try {
                client.unlock(password)
                null
            } catch (e: VaultException) {
                if (e.code == "WRONG_PASSWORD") getString(R.string.password_changed) to true
                else (getString(R.string.cannot_reach, origin) + "\n" + e.message) to true
            } catch (e: IOException) {
                (getString(R.string.cannot_reach, origin) + "\n" + (e.message ?: "")) to true
            }
            runOnUiThread {
                if (isDestroyed) return@runOnUiThread
                if (problem != null) {
                    fail(problem.first, problem.second)
                    return@runOnUiThread
                }
                shareSession(origin, client.session)
                loaded = true
                web.loadUrl(ServerAddress.galleryPage(origin))
            }
        }
    }

    private fun reopenIfLocked() {
        val origin = config.origin ?: return
        val password = config.password ?: return
        val cookies = CookieManager.getInstance().getCookie(origin).orEmpty()
        val token = cookies.split(';').map { it.trim() }
            .firstOrNull { it.startsWith(VaultClient.SESSION_COOKIE + "=") }?.substringAfter('=')
        thread(name = "reopen") {
            val client = VaultClient(origin).apply { session = token }
            val reopened = try {
                if (client.status().unlocked) false else { client.unlock(password); true }
            } catch (e: IOException) {
                false
            }
            if (reopened) runOnUiThread {
                if (isDestroyed) return@runOnUiThread
                shareSession(origin, client.session)
                web.reload()
            }
        }
    }

    /** Gives the WebView the session the app opened, as the server would have. */
    private fun shareSession(origin: String, token: String?) {
        if (token == null) return
        val cookies = CookieManager.getInstance()
        cookies.setAcceptCookie(true)
        cookies.setCookie(origin, "${VaultClient.SESSION_COOKIE}=$token; Path=/; HttpOnly; SameSite=Strict")
        cookies.flush()
    }

    private fun fail(text: String, offerChange: Boolean) {
        notice.visibility = View.VISIBLE
        web.visibility = View.INVISIBLE
        message.text = text
        retry.visibility = View.VISIBLE
        change.visibility = if (offerChange) View.VISIBLE else View.GONE
    }

    private fun changeVault() {
        startActivity(Intent(this, SetupActivity::class.java))
        finish()
    }

    /** What the page can ask of the phone. Called on a WebView thread. */
    inner class Bridge {
        /** The backup screen, which is the phone's and not the vault's. */
        @JavascriptInterface
        fun openBackup() = runOnUiThread { startActivity(Intent(this@MainActivity, BackupActivity::class.java)) }

        /**
         * Hides the status and navigation bars while a picture has the whole
         * screen, and brings them back. A swipe from an edge shows them for a
         * moment, as in any full-screen app.
         */
        @JavascriptInterface
        fun immersive(on: Boolean) = runOnUiThread {
            val bars = WindowCompat.getInsetsController(window, web)
            if (on) {
                bars.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
                bars.hide(WindowInsetsCompat.Type.systemBars())
            } else {
                bars.show(WindowInsetsCompat.Type.systemBars())
            }
        }

        /** The app's own version, which need not be the server's. */
        @JavascriptInterface
        fun version(): String = BuildConfig.VERSION_NAME

        /** Whether backup is on, for the page's settings to say. */
        @JavascriptInterface
        fun backupEnabled(): Boolean = config.rules.enabled

        /** Forget this vault and connect to another. */
        @JavascriptInterface
        fun changeVault() = runOnUiThread {
            BackupWorker.schedule(this@MainActivity, config.rules.copy(enabled = false))
            this@MainActivity.changeVault()
        }
    }
}
