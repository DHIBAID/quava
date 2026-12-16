package com.dhibaid.quava.ui

import android.content.Intent
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.BatteryAlert
import androidx.compose.material.icons.filled.Folder
import androidx.compose.material.icons.filled.MoreVert
import androidx.compose.material.icons.filled.MusicNote
import androidx.compose.material.icons.filled.Mouse
import androidx.compose.material.icons.filled.NotificationsActive
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material.icons.filled.Terminal
import androidx.compose.material.icons.filled.Wifi
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.app.NotificationManagerCompat
import androidx.core.net.toUri
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.compose.runtime.LaunchedEffect
import com.dhibaid.quava.service.BackgroundRestrictions
import com.dhibaid.quava.service.ReceiveLocation
import com.dhibaid.quava.service.LocalNetworkAccess
import com.dhibaid.quava.transport.PairingServer
import com.dhibaid.quava.ui.components.Group
import com.dhibaid.quava.ui.components.ListBox
import com.dhibaid.quava.ui.components.ListDivider
import com.dhibaid.quava.ui.components.ListRow
import com.dhibaid.quava.ui.theme.accentColor

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun HomeScreen(
    server: PairingServer,
    onEnableNotificationAccess: () -> Unit = {},
    onSettingsClick: () -> Unit = {},
    onRemoteControlClick: () -> Unit = {},
    onMediaControlClick: () -> Unit = {},
    onTerminalClick: () -> Unit = {},
    onFilesClick: () -> Unit = {},
    onGrantLocalNetworkAccess: () -> Unit = {},
) {
    val state by server.state.collectAsStateWithLifecycle()
    val context = LocalContext.current
    var menuOpen by remember { mutableStateOf(false) }
    var confirmUnpair by remember { mutableStateOf(false) }
    var showAbout by remember { mutableStateOf(false) }

    // Re-check notification access whenever the user comes back from system settings.
    val lifecycleOwner = LocalLifecycleOwner.current
    var resumeCount by remember { mutableIntStateOf(0) }
    DisposableEffect(lifecycleOwner) {
        val observer = LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_RESUME) resumeCount++
        }
        lifecycleOwner.lifecycle.addObserver(observer)
        onDispose { lifecycleOwner.lifecycle.removeObserver(observer) }
    }
    // The permission prompt pauses and resumes the activity, so this re-checks
    // after the user answers it, and after a trip to system settings.
    val localNetworkAccess = remember(resumeCount) { LocalNetworkAccess.isGranted(context) }
    val notificationAccess = remember(resumeCount) {
        NotificationManagerCompat.getEnabledListenerPackages(context).contains(context.packageName)
    }
    // Folder access can be revoked from system settings, so re-check it too.
    LaunchedEffect(resumeCount) { ReceiveLocation.refresh(context) }
    val saveLocation by ReceiveLocation.state.collectAsStateWithLifecycle()
    val pickSaveFolder = rememberFolderPicker()
    // Battery settings are also changed in system screens, so re-check them
    // on resume too (issue #39).
    var killAcknowledged by remember { mutableIntStateOf(0) }
    val background = remember(resumeCount, killAcknowledged) { BackgroundRestrictions.check(context) }

    Scaffold(
        topBar = {
            TopAppBar(
                // The computer is what this app is about, so it names the screen.
                title = {
                    Column {
                        Text(
                            text = state.hostName ?: "Quava",
                            fontWeight = FontWeight.Bold,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                        ConnectionLabel(paired = state.paired, connected = state.connected)
                    }
                },
                actions = {
                    IconButton(onClick = onSettingsClick) {
                        Icon(Icons.Filled.Settings, contentDescription = "Settings")
                    }
                    Box {
                        IconButton(onClick = { menuOpen = true }) {
                            Icon(Icons.Filled.MoreVert, contentDescription = "More")
                        }
                        DropdownMenu(expanded = menuOpen, onDismissRequest = { menuOpen = false }) {
                            if (state.paired) {
                                DropdownMenuItem(
                                    text = { Text("Unpair", color = MaterialTheme.colorScheme.error) },
                                    onClick = {
                                        menuOpen = false
                                        confirmUnpair = true
                                    },
                                )
                            }
                            DropdownMenuItem(
                                text = { Text("About Quava") },
                                onClick = {
                                    menuOpen = false
                                    showAbout = true
                                },
                            )
                        }
                    }
                },
            )
        },
    ) { innerPadding ->
        Column(
            modifier = Modifier
                .fillMaxSize()
                .padding(innerPadding)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(24.dp),
        ) {
            if (!localNetworkAccess) {
                Notice(
                    icon = Icons.Filled.Wifi,
                    title = "Allow local network access",
                    body = "Quava talks to your computer over your Wi-Fi network. " +
                            "Until you allow this, your computer can't find or connect to this phone.",
                    urgent = true,
                ) {
                    Button(onClick = onGrantLocalNetworkAccess, shape = MaterialTheme.shapes.small) {
                        Text("Allow")
                    }
                }
            }

            when {
                state.confirmationPending -> PairingRequestCard(
                    peerName = state.pendingPeerName,
                    pairingCode = state.pairingCode,
                    onReject = server::rejectPairing,
                    onConfirm = server::confirmPairing,
                )

                state.connected -> Group(title = "Control your computer") {
                    ListRow(
                        title = "Media",
                        subtitle = "What's playing, volume and outputs",
                        icon = Icons.Filled.MusicNote,
                        onClick = onMediaControlClick,
                    )
                    ListDivider()
                    ListRow(
                        title = "Touchpad and keyboard",
                        subtitle = "Move the pointer and type",
                        icon = Icons.Filled.Mouse,
                        onClick = onRemoteControlClick,
                    )
                    ListDivider()
                    ListRow(
                        title = "Terminal",
                        subtitle = "A shell on your computer",
                        icon = Icons.Filled.Terminal,
                        onClick = onTerminalClick,
                    )
                    ListDivider()
                    ListRow(
                        title = "Files",
                        subtitle = "Send and receive files",
                        icon = Icons.Filled.Folder,
                        onClick = onFilesClick,
                    )

                }

                state.paired -> Group(title = null) {
                    ListRow(title = "Not connected", subtitle = state.status)
                }

                else -> HowToPairCard(status = state.status)
            }

                if (!notificationAccess) {
                    NotificationAccessCard(onEnable = onEnableNotificationAccess)
                }

                if (state.paired && (!saveLocation.chosen || saveLocation.accessLost)) {
                    SaveLocationCard(
                        accessLost = saveLocation.accessLost,
                        onUseDefault = { ReceiveLocation.useDefault(context) },
                        onChooseFolder = pickSaveFolder,
                    )
                }

                if (state.paired && background.needsAttention) {
                    BackgroundReliabilityCard(
                        status = background,
                        onAllow = {
                            val intents = if (background.backgroundRestricted) {
                                listOf(BackgroundRestrictions.appInfoIntent(context))
                            } else {
                                BackgroundRestrictions.exemptionIntents(context)
                            }
                            BackgroundRestrictions.launchFirst(context, intents)
                        },
                        onOpenOemSettings = background.oem
                            ?.let { BackgroundRestrictions.oemSettingsIntent(context, it) }
                            ?.let { intent ->
                                {
                                    // If the vendor screen refuses after all, App info
                                    // still holds Android's own background settings.
                                    BackgroundRestrictions.launchFirst(
                                        context,
                                        listOf(intent, BackgroundRestrictions.appInfoIntent(context)),
                                    )
                                }
                            },
                        onLearnMore = {
                            val url = background.oem?.guideUrl ?: "https://dontkillmyapp.com"
                            BackgroundRestrictions.launchFirst(context, listOf(Intent(Intent.ACTION_VIEW, url.toUri())))
                        },
                        onDismissKill = background.recentKill?.let { kill ->
                            {
                                BackgroundRestrictions.acknowledgeKill(context, kill)
                                killAcknowledged++
                            }
                        },
                    )
                }

                Spacer(Modifier.height(8.dp))
        }
    }

    if (confirmUnpair) {
        AlertDialog(
            onDismissRequest = { confirmUnpair = false },
            title = { Text("Unpair ${state.hostName ?: "this computer"}?") },
            text = {
                Text(
                    "Your phone and the computer will both forget each other. " +
                            "You'll need to pair again to reconnect."
                )
            },
            confirmButton = {
                TextButton(
                    onClick = {
                        confirmUnpair = false
                        server.unpair()
                    },
                ) {
                    Text("Unpair", color = MaterialTheme.colorScheme.error)
                }
            },
            dismissButton = {
                TextButton(onClick = { confirmUnpair = false }) { Text("Cancel") }
            },
        )
    }

    if (showAbout) {
        val version = remember {
            runCatching {
                context.packageManager.getPackageInfo(context.packageName, 0).versionName
            }.getOrNull() ?: "unknown"
        }
        AlertDialog(
            onDismissRequest = { showAbout = false },
            title = { Text("Quava") },
            text = { Text("Version $version\n\nConnect your phone to your Linux computer.") },
            confirmButton = {
                TextButton(onClick = { showAbout = false }) { Text("Close") }
            },
        )
    }
}

// ---- Pieces -------------------------------------------------------------------------

/** "● Connected" under the computer's name in the top bar. */
@Composable
private fun ConnectionLabel(paired: Boolean, connected: Boolean) {
    val colors = MaterialTheme.colorScheme
    Row(verticalAlignment = Alignment.CenterVertically) {
        Box(
            modifier = Modifier
                .size(7.dp)
                .clip(CircleShape)
                .background(if (connected) colors.primary else colors.outline),
        )
        Spacer(Modifier.size(6.dp))
        Text(
            text = when {
                connected -> "Connected"
                paired -> "Offline"
                else -> "Not paired"
            },
            style = MaterialTheme.typography.labelMedium,
            color = colors.onSurfaceVariant,
        )
    }
}

/**
 * Something that needs the user's attention: an icon, a title, a sentence or
 * two, and the buttons that fix it. [urgent] tints it with the error colours.
 */
@Composable
@OptIn(ExperimentalLayoutApi::class)
private fun Notice(
    icon: ImageVector,
    title: String,
    body: String,
    urgent: Boolean = false,
    actions: @Composable () -> Unit,
) {
    val colors = MaterialTheme.colorScheme
    val container = if (urgent) colors.errorContainer else colors.surfaceContainerLow
    val content = if (urgent) colors.onErrorContainer else colors.onSurface
    val secondary = if (urgent) colors.onErrorContainer else colors.onSurfaceVariant

    Surface(
        modifier = Modifier.fillMaxWidth(),
        shape = MaterialTheme.shapes.medium,
        color = container,
        contentColor = content,
    ) {
        Column(
            modifier = Modifier.padding(start = 16.dp, end = 8.dp, top = 14.dp, bottom = 6.dp),
        ) {
            Row(horizontalArrangement = Arrangement.spacedBy(16.dp)) {
                Icon(
                    imageVector = icon,
                    contentDescription = null,
                    tint = if (urgent) content else accentColor(),
                    modifier = Modifier.size(22.dp),
                )
                Column(modifier = Modifier.weight(1f).padding(end = 8.dp)) {
                    Text(
                        text = title,
                        style = MaterialTheme.typography.bodyLarge,
                        fontWeight = FontWeight.Medium,
                    )
                    Spacer(Modifier.height(2.dp))
                    Text(text = body, style = MaterialTheme.typography.bodySmall, color = secondary)
                }
            }
            FlowRow(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(4.dp, Alignment.End),
            ) {
                actions()
            }
        }
    }
}

/**
 * First-run setup for received files: keep the default, which needs no
 * permission, or pick a folder, which Android only allows after the user
 * grants Quava access to it in the system picker.
 */
@Composable
private fun SaveLocationCard(accessLost: Boolean, onUseDefault: () -> Unit, onChooseFolder: () -> Unit) {
    Notice(
        icon = Icons.Filled.Folder,
        title = if (accessLost) "Quava can't save to your folder anymore" else "Where should files from your computer go?",
        body = if (accessLost) {
            "Access to the folder you picked was removed, so files are going to ${ReceiveLocation.defaultLabel()} " +
                    "for now. Pick the folder again to give Quava access."
        } else {
            "They go to ${ReceiveLocation.defaultLabel()} unless you pick another folder. " +
                    "Android asks you to allow access to a folder you pick."
        },
        urgent = accessLost,
    ) {
        TextButton(onClick = onUseDefault) { Text("Use ${ReceiveLocation.defaultLabel()}") }
        Button(onClick = onChooseFolder, shape = MaterialTheme.shapes.small) { Text("Choose folder") }
    }
}

@Composable
private fun NotificationAccessCard(onEnable: () -> Unit) {
    Notice(
        icon = Icons.Filled.NotificationsActive,
        title = "Show phone notifications on your computer",
        body = "Quava needs notification access to forward them.",
    ) {
        TextButton(onClick = onEnable) { Text("Enable") }
    }
}

/**
 * Explains why the computer may lose the phone in the background and offers
 * the one fix that applies: Android's battery-optimization exemption, the
 * "Unrestricted" battery setting, or the phone maker's own battery manager.
 */
@Composable
private fun BackgroundReliabilityCard(
    status: BackgroundRestrictions.Status,
    onAllow: () -> Unit,
    onOpenOemSettings: (() -> Unit)?,
    onLearnMore: () -> Unit,
    onDismissKill: (() -> Unit)?,
) {
    val oemName = status.oem?.displayName

    val title = when {
        status.recentKill != null -> "Quava was stopped in the background"
        status.backgroundRestricted -> "Background use is restricted"
        else -> "Battery optimization may disconnect Quava"
    }
    val body = buildString {
        status.recentKill?.let { append(it.description).append(' ') }
        append("Your computer can only reach this phone while Quava keeps running in the background. ")
        when {
            status.backgroundRestricted ->
                append("Set Quava's battery usage to \"Unrestricted\" in its app settings.")
            !status.ignoringBatteryOptimizations ->
                append("Allow Quava to ignore battery optimization so Android doesn't pause it.")
            oemName != null ->
                append("$oemName phones have an extra battery saver; allow Quava to run in the background there too.")
            else ->
                append("Check that no battery saver app is closing it.")
        }
    }
    val fixInAndroid = status.backgroundRestricted || !status.ignoringBatteryOptimizations

    Notice(icon = Icons.Filled.BatteryAlert, title = title, body = body) {
        onDismissKill?.let { TextButton(onClick = it) { Text("Dismiss") } }
        TextButton(onClick = onLearnMore) { Text("Learn more") }
        if (onOpenOemSettings != null) {
            OutlinedButton(onClick = onOpenOemSettings, shape = MaterialTheme.shapes.small) {
                Text("$oemName settings")
            }
        }
        if (fixInAndroid) {
            Button(onClick = onAllow, shape = MaterialTheme.shapes.small) {
                Text(if (status.backgroundRestricted) "App settings" else "Allow")
            }
        }
    }
}

@Composable
private fun HowToPairCard(status: String) {
    val colors = MaterialTheme.colorScheme

    Group(title = "Pair with your computer", description = status) {
        listOf(
            "Keep Quava open on this phone.",
            "On your computer, open Quava and search for phones.",
            "Pick this phone, then check that the codes match.",
        ).forEachIndexed { index, step ->
            if (index > 0) ListDivider()
            Row(
                modifier = Modifier.padding(horizontal = 16.dp, vertical = 14.dp),
                horizontalArrangement = Arrangement.spacedBy(16.dp),
            ) {
                Text(
                    text = "${index + 1}",
                    style = MaterialTheme.typography.bodyLarge,
                    fontWeight = FontWeight.Bold,
                    color = accentColor(),
                )
                Text(text = step, style = MaterialTheme.typography.bodyLarge, color = colors.onSurface)
            }
        }
    }
}

@Composable
private fun PairingRequestCard(
    peerName: String,
    pairingCode: String,
    onReject: () -> Unit,
    onConfirm: () -> Unit,
) {
    val colors = MaterialTheme.colorScheme

    ListBox {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(20.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Text(
                text = "Pair with $peerName?",
                style = MaterialTheme.typography.titleMedium,
                fontWeight = FontWeight.Bold,
                textAlign = TextAlign.Center,
            )
            Spacer(Modifier.height(4.dp))
            Text(
                text = "Check that this code matches the one on your computer.",
                style = MaterialTheme.typography.bodySmall,
                color = colors.onSurfaceVariant,
                textAlign = TextAlign.Center,
            )
            Spacer(Modifier.height(16.dp))
            Text(
                text = pairingCode,
                fontSize = 36.sp,
                fontWeight = FontWeight.Bold,
                letterSpacing = 4.sp,
            )
            Spacer(Modifier.height(20.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                OutlinedButton(
                    onClick = onReject,
                    modifier = Modifier.weight(1f),
                    shape = MaterialTheme.shapes.small,
                ) {
                    Text("Reject")
                }
                Button(
                    onClick = onConfirm,
                    modifier = Modifier.weight(1f),
                    shape = MaterialTheme.shapes.small,
                ) {
                    Text("Pair")
                }
            }
        }
    }
}
