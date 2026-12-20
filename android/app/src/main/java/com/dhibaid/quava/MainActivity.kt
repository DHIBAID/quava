package com.dhibaid.quava

import android.Manifest
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.IBinder
import android.provider.Settings
import androidx.activity.ComponentActivity
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.compose.setContent
import androidx.activity.compose.BackHandler
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.core.content.edit
import androidx.lifecycle.lifecycleScope
import androidx.core.content.ContextCompat
import androidx.core.content.IntentCompat
import androidx.core.os.BundleCompat
import com.dhibaid.quava.service.LocalNetworkAccess
import com.dhibaid.quava.service.QuavaService
import com.dhibaid.quava.ui.ComputerFilesScreen
import com.dhibaid.quava.ui.FilesScreen
import com.dhibaid.quava.ui.HomeScreen
import com.dhibaid.quava.ui.MediaControlScreen
import com.dhibaid.quava.ui.SettingsScreen
import com.dhibaid.quava.ui.RemoteControlScreen
import com.dhibaid.quava.ui.SshTerminalScreen
import com.dhibaid.quava.ui.theme.QuavaTheme

class MainActivity : ComponentActivity() {
    private var service by mutableStateOf<QuavaService?>(null)
    private var openMediaRequested by mutableStateOf(false)
    private var openFilesRequested by mutableStateOf(false)

    /** Files shared to Quava from another app, waiting for the service to send them. */
    private var sharedFiles by mutableStateOf<List<Uri>>(emptyList())

    private val conn = object : ServiceConnection {
        override fun onServiceConnected(n: ComponentName, b: IBinder) {
            service = (b as QuavaService.LocalBinder).service()

            if (intent.getBooleanExtra("STOP_RING", false)) {
                service?.stopRing()
                intent.removeExtra("STOP_RING")
            }
        }

        override fun onServiceDisconnected(n: ComponentName) {
            service = null
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)

        if (intent.getBooleanExtra("STOP_RING", false)) {
            service?.stopRing()
            intent.removeExtra("STOP_RING")
        }
        if (intent.getBooleanExtra(QuavaService.EXTRA_OPEN_MEDIA, false)) {
            openMediaRequested = true
            intent.removeExtra(QuavaService.EXTRA_OPEN_MEDIA)
        }
        if (intent.getBooleanExtra(QuavaService.EXTRA_OPEN_FILES, false)) {
            openFilesRequested = true
            intent.removeExtra(QuavaService.EXTRA_OPEN_FILES)
        }
        takeSharedFiles(intent)
    }

    /** Picks up files from the share sheet ("Send to computer"). */
    private fun takeSharedFiles(intent: Intent) {
        val uris = when (intent.action) {
            Intent.ACTION_SEND ->
                listOfNotNull(IntentCompat.getParcelableExtra(intent, Intent.EXTRA_STREAM, Uri::class.java))

            Intent.ACTION_SEND_MULTIPLE ->
                IntentCompat.getParcelableArrayListExtra(intent, Intent.EXTRA_STREAM, Uri::class.java).orEmpty()

            else -> return
        }.filter(::isShareable)
        if (uris.isNotEmpty()) sharedFiles = sharedFiles + uris
    }

    /**
     * Only content another app hands over through a provider: not raw file
     * paths, and nothing of Quava's own, which this exported activity would
     * otherwise read with Quava's permissions for whoever asked.
     */
    private fun isShareable(uri: Uri): Boolean {
        if (uri.scheme != "content") return false
        val authority = uri.authority ?: return false
        if (authority == packageName || authority.startsWith("$packageName.")) return false
        val owner = runCatching { packageManager.resolveContentProvider(authority, 0)?.packageName }.getOrNull()
        return owner != packageName
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        // Shares not handed to the service yet (it may bind after a rotation).
        outState.putParcelableArrayList(STATE_PENDING_SHARES, ArrayList(sharedFiles))
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        openMediaRequested = intent.getBooleanExtra(QuavaService.EXTRA_OPEN_MEDIA, false)
        openFilesRequested = intent.getBooleanExtra(QuavaService.EXTRA_OPEN_FILES, false)
        // A recreated activity (rotation) still holds the share intent, which
        // was taken already; only what the service hadn't accepted is pending.
        if (savedInstanceState == null) {
            takeSharedFiles(intent)
        } else {
            sharedFiles = BundleCompat.getParcelableArrayList(savedInstanceState, STATE_PENDING_SHARES, Uri::class.java)
                .orEmpty()
        }

        val serviceIntent = Intent(this, QuavaService::class.java)
        ContextCompat.startForegroundService(this, serviceIntent)
        bindService(serviceIntent, conn, BIND_AUTO_CREATE)

        setContent {
            QuavaTheme {
                var settingsOpen by remember { mutableStateOf(false) }
                var remoteControlOpen by remember { mutableStateOf(false) }
                var mediaControlOpen by remember {
                    mutableStateOf(
                        intent.getBooleanExtra(
                            QuavaService.EXTRA_OPEN_MEDIA,
                            false
                        )
                    )
                }
                var terminalOpen by remember { mutableStateOf(false) }
                var filesOpen by remember { mutableStateOf(false) }
                var computerFilesOpen by remember { mutableStateOf(false) }

                // Screens earlier in the `when` below would hide Files.
                fun showFiles() {
                    remoteControlOpen = false
                    mediaControlOpen = false
                    computerFilesOpen = false
                    filesOpen = true
                }

                // Android shows one permission prompt at a time and drops a
                // request made while another is open, so everything asked for
                // at launch goes through this single request.
                val launchPermissions = rememberLauncherForActivityResult(
                    ActivityResultContracts.RequestMultiplePermissions()
                ) { results ->
                    if (LocalNetworkAccess.permission?.let { it in results } == true) {
                        LocalNetworkAccess.markAsked(this@MainActivity)
                    }
                    service?.ensureNetworking()
                }

                val localNetworkLauncher = rememberLauncherForActivityResult(
                    ActivityResultContracts.RequestPermission()
                ) {
                    LocalNetworkAccess.markAsked(this@MainActivity)
                    service?.ensureNetworking()
                }

                LaunchedEffect(Unit) {
                    val prefs = getSharedPreferences("quava-permissions", MODE_PRIVATE)
                    val wanted = buildList {
                        // Android 17+: without it Quava cannot reach the computer at all.
                        LocalNetworkAccess.permission
                            ?.takeIf { !LocalNetworkAccess.isGranted(this@MainActivity) }
                            ?.let(::add)

                        if (
                            Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
                            !isGranted(Manifest.permission.POST_NOTIFICATIONS)
                        ) {
                            add(Manifest.permission.POST_NOTIFICATIONS)
                        }

                        // Optional, asked once: lets the computer show whether the
                        // phone is on 4G or 5G, and mute itself during calls.
                        if (
                            !prefs.getBoolean("asked_phone_state", false) &&
                            !isGranted(Manifest.permission.READ_PHONE_STATE)
                        ) {
                            prefs.edit { putBoolean("asked_phone_state", true) }
                            add(Manifest.permission.READ_PHONE_STATE)
                        }
                    }
                    if (wanted.isNotEmpty()) launchPermissions.launch(wanted.toTypedArray())
                }

                LaunchedEffect(openFilesRequested) {
                    if (openFilesRequested) {
                        showFiles()
                        openFilesRequested = false
                    }
                }

                LaunchedEffect(service, sharedFiles) {
                    val files = sharedFiles
                    val bound = service ?: return@LaunchedEffect
                    if (files.isNotEmpty()) {
                        bound.server.files.send(files)
                        sharedFiles = sharedFiles - files.toSet()
                        showFiles()
                    }
                }

                LaunchedEffect(openMediaRequested) {
                    if (openMediaRequested) {
                        mediaControlOpen = true
                        openMediaRequested = false
                    }
                }

                service?.let {
                    when {
                        remoteControlOpen -> {
                            BackHandler { remoteControlOpen = false }
                            RemoteControlScreen(server = it.server, onBack = { remoteControlOpen = false })
                        }

                        mediaControlOpen -> {
                            BackHandler { mediaControlOpen = false }
                            MediaControlScreen(server = it.server, onBack = { mediaControlOpen = false })
                        }

                        computerFilesOpen -> {
                            BackHandler { computerFilesOpen = false }
                            ComputerFilesScreen(server = it.server, onBack = { computerFilesOpen = false })
                        }

                        filesOpen -> {
                            BackHandler { filesOpen = false }
                            FilesScreen(
                                server = it.server,
                                onBack = { filesOpen = false },
                                onBrowseComputer = { computerFilesOpen = true },
                            )
                        }

                        terminalOpen -> {
                            BackHandler { terminalOpen = false }
                            SshTerminalScreen(
                                server = it.server,
                                scope = lifecycleScope,
                                onBack = { terminalOpen = false },
                            )
                        }

                        settingsOpen -> {
                            BackHandler { settingsOpen = false }
                            SettingsScreen(
                                onBack = { settingsOpen = false }
                            )
                        }

                        else -> HomeScreen(
                            server = it.server,
                            onSettingsClick = { settingsOpen = true },
                            onRemoteControlClick = { remoteControlOpen = true },
                            onMediaControlClick = { mediaControlOpen = true },
                            onTerminalClick = { terminalOpen = true },
                            onFilesClick = { filesOpen = true },
                            onGrantLocalNetworkAccess = {
                                val permission = LocalNetworkAccess.permission
                                if (permission == null) {
                                    it.ensureNetworking()
                                } else if (LocalNetworkAccess.isPermanentlyDenied(this@MainActivity)) {
                                    // Android no longer shows the prompt; the
                                    // switch is in Quava's app settings.
                                    startActivity(LocalNetworkAccess.appSettingsIntent(this@MainActivity))
                                } else {
                                    localNetworkLauncher.launch(permission)
                                }
                            },
                            onEnableNotificationAccess = {
                                startActivity(Intent(Settings.ACTION_NOTIFICATION_LISTENER_SETTINGS))
                            },
                        )
                    }
                }
            }
        }
    }

    override fun onResume() {
        super.onResume()
        // Covers access granted from system settings while Quava was in the background.
        service?.ensureNetworking()
    }

    private fun isGranted(permission: String) =
        ContextCompat.checkSelfPermission(this, permission) == PackageManager.PERMISSION_GRANTED

    override fun onDestroy() {
        unbindService(conn)
        super.onDestroy()
    }

    private companion object {
        const val STATE_PENDING_SHARES = "pending_shares"
    }
}
