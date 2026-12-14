package com.dhibaid.quava

import android.Manifest
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.content.pm.PackageManager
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
import com.dhibaid.quava.service.LocalNetworkAccess
import com.dhibaid.quava.service.QuavaService
import com.dhibaid.quava.ui.HomeScreen
import com.dhibaid.quava.ui.MediaControlScreen
import com.dhibaid.quava.ui.NotificationSettingsScreen
import com.dhibaid.quava.ui.RemoteControlScreen
import com.dhibaid.quava.ui.SshTerminalScreen
import com.dhibaid.quava.ui.theme.QuavaTheme

class MainActivity : ComponentActivity() {
    private var service by mutableStateOf<QuavaService?>(null)
    private var openMediaRequested by mutableStateOf(false)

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
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        openMediaRequested = intent.getBooleanExtra(QuavaService.EXTRA_OPEN_MEDIA, false)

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
                            NotificationSettingsScreen(
                                onBack = { settingsOpen = false }
                            )
                        }

                        else -> HomeScreen(
                            server = it.server,
                            onSettingsClick = { settingsOpen = true },
                            onRemoteControlClick = { remoteControlOpen = true },
                            onMediaControlClick = { mediaControlOpen = true },
                            onTerminalClick = { terminalOpen = true },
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
}
