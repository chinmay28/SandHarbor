package com.sandvault.gallery

import android.content.Intent
import android.os.Bundle
import android.view.View
import android.view.inputmethod.EditorInfo
import android.widget.Button
import android.widget.EditText
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import com.sandvault.gallery.core.ServerAddress
import com.sandvault.gallery.core.VaultClient
import com.sandvault.gallery.core.VaultException
import java.io.IOException
import kotlin.concurrent.thread

/** The first screen: which vault, and its password. */
class SetupActivity : AppCompatActivity() {
    private lateinit var address: EditText
    private lateinit var password: EditText
    private lateinit var error: TextView
    private lateinit var connect: Button

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_setup)
        findViewById<View>(R.id.root).fitSystemBars()
        address = findViewById(R.id.address)
        password = findViewById(R.id.password)
        error = findViewById(R.id.error)
        connect = findViewById(R.id.connect)
        findViewById<TextView>(R.id.version).text = getString(R.string.setup_version, BuildConfig.VERSION_NAME)

        Config(this).origin?.let { address.setText(it) }
        connect.setOnClickListener { submit() }
        password.setOnEditorActionListener { _, action, _ ->
            if (action == EditorInfo.IME_ACTION_GO) submit()
            action == EditorInfo.IME_ACTION_GO
        }
    }

    private fun submit() {
        val origin = ServerAddress.normalize(address.text.toString())
        if (origin == null) {
            show(getString(R.string.setup_bad_address))
            return
        }
        val secret = password.text.toString()
        if (secret.isEmpty()) {
            password.requestFocus()
            return
        }
        error.visibility = View.GONE
        connect.isEnabled = false
        connect.setText(R.string.setup_connecting)

        thread(name = "setup") {
            val problem: String? = try {
                val client = VaultClient(origin)
                if (!client.status().initialized) {
                    getString(R.string.setup_no_vault, origin)
                } else {
                    client.unlock(secret)
                    null
                }
            } catch (e: VaultException) {
                if (e.code == "WRONG_PASSWORD" || e.status == 401) getString(R.string.setup_wrong_password)
                else getString(R.string.setup_unreachable, origin, e.message)
            } catch (e: IOException) {
                getString(R.string.setup_unreachable, origin, e.message ?: e.javaClass.simpleName)
            } catch (e: RuntimeException) {
                // Not a SAND server: its answer was not what one says.
                getString(R.string.setup_unreachable, origin, e.message ?: e.javaClass.simpleName)
            }
            runOnUiThread {
                if (isDestroyed) return@runOnUiThread
                if (problem != null) {
                    connect.isEnabled = true
                    connect.setText(R.string.setup_connect)
                    show(problem)
                    return@runOnUiThread
                }
                val config = Config(this)
                // Another vault holds none of what was sent to the last one.
                if (config.origin != origin) config.disconnect()
                config.origin = origin
                config.password = secret
                startActivity(Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP))
                finish()
            }
        }
    }

    private fun show(message: String) {
        error.text = message
        error.visibility = View.VISIBLE
    }
}
