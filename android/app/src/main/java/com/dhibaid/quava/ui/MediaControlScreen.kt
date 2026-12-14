package com.dhibaid.quava.ui

import android.os.SystemClock
import android.graphics.BitmapFactory
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.automirrored.filled.VolumeOff
import androidx.compose.material.icons.automirrored.filled.VolumeUp
import androidx.compose.material.icons.filled.ArrowDropDown
import androidx.compose.material.icons.filled.Check
import androidx.compose.material.icons.filled.MusicNote
import androidx.compose.material.icons.filled.Pause
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material.icons.filled.Repeat
import androidx.compose.material.icons.filled.RepeatOne
import androidx.compose.material.icons.filled.Shuffle
import androidx.compose.material.icons.filled.SkipNext
import androidx.compose.material.icons.filled.SkipPrevious
import androidx.compose.material.icons.filled.Speaker
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Slider
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import coil.compose.AsyncImage
import com.dhibaid.quava.model.AudioOutputDevice
import com.dhibaid.quava.model.HostMediaState
import com.dhibaid.quava.model.MediaActions
import com.dhibaid.quava.model.MediaControl
import com.dhibaid.quava.transport.PairingServer
import android.os.Build
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material.icons.filled.KeyboardArrowDown
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.TextButton
import androidx.compose.ui.draw.BlurredEdgeTreatment
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.blur
import androidx.compose.ui.draw.scale
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.graphics.ColorMatrix
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.style.TextOverflow
import com.dhibaid.quava.ui.components.Group
import com.dhibaid.quava.ui.components.ListDivider
import com.dhibaid.quava.ui.components.QuavaSlider
import com.dhibaid.quava.ui.components.RadioDot
import com.dhibaid.quava.ui.components.ScreenTopBar
import com.dhibaid.quava.ui.theme.accentColor
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext
import kotlin.math.roundToLong
import androidx.compose.foundation.basicMarquee
import androidx.compose.foundation.MarqueeAnimationMode
import androidx.compose.foundation.border
import androidx.compose.ui.layout.ContentScale

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun MediaControlScreen(
    server: PairingServer,
    onBack: () -> Unit,
) {
    val state by server.mediaState.collectAsStateWithLifecycle()
    var showSystemAudio by remember { mutableStateOf(false) }

    if (showSystemAudio) {
        SystemAudioScreen(
            server = server,
            state = state,
            onBack = { showSystemAudio = false },
        )
        return
    }

    var volume by remember {
        mutableFloatStateOf(state.volume.toFloat().coerceIn(0f, 1f))
    }

    val send: (MediaControl) -> Unit = { server.sendMediaControl(it) }

    // Request a snapshot when the screen opens. Subsequent state comes from
    // the daemon's MPRIS event stream.
    LaunchedEffect(server) {
        send(MediaControl(MediaActions.STATE))
    }

    LaunchedEffect(state.volume) {
        volume = state.volume.toFloat().coerceIn(0f, 1f)
    }

    val decodedArtwork by produceState<ImageBitmap?>(initialValue = null, key1 = state.artwork) {
        val bytes = state.artwork
        value = if (bytes == null) null else withContext(Dispatchers.Default) {
            BitmapFactory.decodeByteArray(bytes, 0, bytes.size)?.asImageBitmap()
        }
    }
    val artworkUrl = state.artworkUrl.takeIf { it.startsWith("https://") || it.startsWith("http://") }
    val dark = isSystemInDarkTheme()

    Box(modifier = Modifier.fillMaxSize().background(MaterialTheme.colorScheme.background)) {
        // The cover, blurred huge behind everything, like the desktop player.
        // Blur needs Android 12; older phones just get the plain background.
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            val backdrop = Modifier
                .fillMaxSize()
                .scale(1.4f)
                .blur(80.dp, BlurredEdgeTreatment.Unbounded)
                .alpha(if (dark) 0.35f else 0.18f)
            // Same as the desktop: 40% brightness in the dark theme.
            val dim = if (dark) {
                ColorFilter.colorMatrix(ColorMatrix().apply { setToScale(0.4f, 0.4f, 0.4f, 1f) })
            } else null
            when {
                decodedArtwork != null -> Image(
                    bitmap = decodedArtwork!!,
                    contentDescription = null,
                    contentScale = ContentScale.Crop,
                    colorFilter = dim,
                    modifier = backdrop,
                )

                artworkUrl != null -> AsyncImage(
                    model = artworkUrl,
                    contentDescription = null,
                    contentScale = ContentScale.Crop,
                    colorFilter = dim,
                    modifier = backdrop,
                )
            }
        }

        Scaffold(
            containerColor = Color.Transparent,
            // A transparent container makes Material derive black content;
            // name the colour so titles and icons stay light on the backdrop.
            contentColor = MaterialTheme.colorScheme.onBackground,
            topBar = {
                ScreenTopBar(
                    title = { PlayerSelector(state = state, onSelect = { send(MediaControl(MediaActions.SELECT_PLAYER, busName = it)) }) },
                    onBack = onBack,
                    containerColor = Color.Transparent,
                    actions = {
                        IconButton(onClick = { showSystemAudio = true }) {
                            Icon(
                                imageVector = Icons.Filled.Speaker,
                                contentDescription = "Audio outputs",
                            )
                        }
                    },
                )
            },
        ) { padding ->
            // Fits the screen without scrolling: the cover takes whatever
            // height the controls leave.
            Column(
                modifier = Modifier
                    .fillMaxSize()
                    .padding(padding)
                    .padding(start = 24.dp, end = 24.dp, top = 8.dp, bottom = 24.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(16.dp, Alignment.CenterVertically),
            ) {
                Box(
                    modifier = Modifier
                        .weight(1f, fill = false)
                        .widthIn(max = 320.dp)
                        .aspectRatio(1f, matchHeightConstraintsFirst = true)
                        .shadow(12.dp, MaterialTheme.shapes.medium)
                        .clip(MaterialTheme.shapes.medium)
                        .background(MaterialTheme.colorScheme.surfaceContainerHigh),
                    contentAlignment = Alignment.Center,
                ) {
                    when {
                        decodedArtwork != null -> Image(
                            bitmap = decodedArtwork!!,
                            modifier = Modifier.fillMaxSize(),
                            contentDescription = "Album artwork",
                            contentScale = ContentScale.Crop,
                        )

                        artworkUrl != null -> AsyncImage(
                            model = artworkUrl,
                            modifier = Modifier.fillMaxSize(),
                            contentDescription = "Album artwork",
                            contentScale = ContentScale.Crop,
                        )

                        else -> Icon(
                            imageVector = Icons.Filled.MusicNote,
                            contentDescription = null,
                            modifier = Modifier.size(72.dp),
                            tint = MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                    }
                }

                Column(horizontalAlignment = Alignment.CenterHorizontally) {
                    Text(
                        text = state.title,
                        style = MaterialTheme.typography.titleLarge,
                        fontWeight = FontWeight.Bold,
                        maxLines = 1,
                        textAlign = TextAlign.Center,
                        modifier = Modifier.basicMarquee(iterations = Int.MAX_VALUE),
                    )
                    Text(
                        text = when {
                            state.error != null -> state.error.orEmpty()
                            else -> listOf(state.artists, state.album).filter { it.isNotBlank() }.joinToString(" · ")
                        },
                        style = MaterialTheme.typography.bodyMedium,
                        color = if (state.error != null) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        textAlign = TextAlign.Center,
                    )
                }

                PlaybackProgress(
                    state = state,
                    onSeek = { positionMs ->
                        send(MediaControl(action = MediaActions.SEEK_TO, positionMs = positionMs))
                    },
                )

                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceEvenly,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    ToggleIcon(
                        icon = Icons.Filled.Shuffle,
                        description = "Shuffle",
                        active = state.shuffle,
                        enabled = state.available,
                    ) { send(MediaControl(MediaActions.SHUFFLE, enabled = !state.shuffle)) }

                    IconButton(
                        onClick = { send(MediaControl(MediaActions.PREVIOUS)) },
                        enabled = state.available && state.canGoPrevious,
                    ) {
                        Icon(Icons.Filled.SkipPrevious, contentDescription = "Previous", modifier = Modifier.size(30.dp))
                    }

                    Box(
                        modifier = Modifier
                            .size(64.dp)
                            .clip(CircleShape)
                            .background(MaterialTheme.colorScheme.primary)
                            .clickable(enabled = state.available) { send(MediaControl(MediaActions.PLAY_PAUSE)) },
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = if (state.playbackStatus == "Playing") Icons.Filled.Pause else Icons.Filled.PlayArrow,
                            contentDescription = "Play or pause",
                            modifier = Modifier.size(34.dp),
                            tint = MaterialTheme.colorScheme.onPrimary,
                        )
                    }

                    IconButton(
                        onClick = { send(MediaControl(MediaActions.NEXT)) },
                        enabled = state.available && state.canGoNext,
                    ) {
                        Icon(Icons.Filled.SkipNext, contentDescription = "Next", modifier = Modifier.size(30.dp))
                    }

                    ToggleIcon(
                        icon = if (state.loopStatus == "Track") Icons.Filled.RepeatOne else Icons.Filled.Repeat,
                        description = "Repeat: ${state.loopStatus}",
                        active = state.loopStatus != "None",
                        enabled = state.available,
                    ) { send(MediaControl(MediaActions.LOOP, loopStatus = nextLoop(state.loopStatus))) }
                }

                Row(
                    modifier = Modifier.widthIn(max = 280.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Icon(
                        Icons.AutoMirrored.Filled.VolumeUp,
                        contentDescription = null,
                        tint = MaterialTheme.colorScheme.onSurfaceVariant,
                        modifier = Modifier.size(20.dp),
                    )
                    QuavaSlider(
                        value = volume,
                        enabled = state.available,
                        onValueChange = { volume = it },
                        onValueChangeFinished = {
                            send(MediaControl(action = MediaActions.VOLUME, volume = volume.toDouble()))
                        },
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }
    }
}

/** Shuffle/repeat: tinted with the accent on a soft square when on, like the desktop. */
@Composable
private fun ToggleIcon(
    icon: ImageVector,
    description: String,
    active: Boolean,
    enabled: Boolean,
    onClick: () -> Unit,
) {
    IconButton(
        onClick = onClick,
        enabled = enabled,
        modifier = Modifier
            .clip(MaterialTheme.shapes.small)
            .background(if (active) MaterialTheme.colorScheme.primary.copy(alpha = 0.18f) else Color.Transparent),
    ) {
        Icon(
            icon,
            contentDescription = description,
            tint = if (active) accentColor() else MaterialTheme.colorScheme.onSurface,
        )
    }
}

/**
 * The seek slider and elapsed/total time labels. Position interpolation lives
 * here so the 250ms tick only recomposes this subtree, not the whole screen.
 */
@Composable
private fun PlaybackProgress(
    state: HostMediaState,
    onSeek: (positionMs: Long) -> Unit,
) {
    var progress by remember { mutableFloatStateOf(0f) }
    var seeking by remember { mutableStateOf(false) }

    LaunchedEffect(
        state.positionUs,
        state.durationUs,
        state.playbackStatus,
        seeking,
    ) {
        if (seeking) return@LaunchedEffect
        if (state.durationUs <= 0L) {
            if (progress != 0f) progress = 0f
            return@LaunchedEffect
        }

        val basePositionUs = state.positionUs
            .coerceIn(0L, state.durationUs)
        val startTime = SystemClock.elapsedRealtime()

        if (state.playbackStatus != "Playing") {
            val nextProgress = (
                basePositionUs.toDouble() / state.durationUs
                ).toFloat().coerceIn(0f, 1f)
            if (progress != nextProgress) progress = nextProgress
            return@LaunchedEffect
        }

        while (true) {
            val elapsedUs =
                (SystemClock.elapsedRealtime() - startTime) * 1_000L

            val currentPositionUs = (basePositionUs + elapsedUs)
                .coerceAtMost(state.durationUs)
            val nextProgress = (
                currentPositionUs.toDouble() / state.durationUs
                ).toFloat().coerceIn(0f, 1f)
            if (progress != nextProgress) progress = nextProgress

            delay(250)
        }
    }

    // One unit, so the parent's spacing doesn't push the times off the bar.
    Column(modifier = Modifier.fillMaxWidth()) {
    QuavaSlider(
        value = progress,
        modifier = Modifier.fillMaxWidth(),
        enabled = state.available &&
                state.canSeek &&
                state.durationUs > 0L,
        onValueChange = {
            seeking = true
            progress = it
        },
        onValueChangeFinished = {
            val targetUs =
                (state.durationUs.toDouble() * progress).roundToLong()
            onSeek(targetUs / 1_000)
            seeking = false
        },
    )

    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Text(
            formatTime((state.durationUs * progress).toLong()),
            style = MaterialTheme.typography.labelSmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Text(
            formatTime(state.durationUs),
            style = MaterialTheme.typography.labelSmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun SystemAudioScreen(
    server: PairingServer,
    state: HostMediaState,
    onBack: () -> Unit,
) {
    val send: (MediaControl) -> Unit = { server.sendMediaControl(it) }

    LaunchedEffect(Unit) {
        send(MediaControl(MediaActions.SYSTEM_AUDIO_STATE))
    }

    Scaffold(
        topBar = { ScreenTopBar(title = "Audio outputs", onBack = onBack) },
    ) { padding ->
        Column(
            modifier = Modifier
                .fillMaxSize()
                .padding(padding)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp, vertical = 8.dp),
        ) {
            Group(title = "Output devices", description = "Where your computer plays sound") {
                if (state.outputDevices.isEmpty()) {
                    Text(
                        text = "No output devices found. Check that PipeWire or PulseAudio is running.",
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        style = MaterialTheme.typography.bodyMedium,
                        modifier = Modifier.padding(16.dp),
                    )
                }
                // Default first; sortedBy is stable, so the host's order is kept otherwise.
                val devices = remember(state.outputDevices) {
                    state.outputDevices.sortedBy { !it.isDefault }
                }
                devices.forEachIndexed { index, device ->
                    if (index > 0) ListDivider()
                    OutputDeviceRow(
                        device = device,
                        onVolume = { newVolume ->
                            send(
                                MediaControl(
                                    action = MediaActions.SYSTEM_AUDIO_VOLUME,
                                    busName = device.name,
                                    volume = newVolume,
                                ),
                            )
                        },
                        onMute = { muted ->
                            send(
                                MediaControl(
                                    action = MediaActions.SYSTEM_AUDIO_MUTE,
                                    busName = device.name,
                                    enabled = muted,
                                ),
                            )
                        },
                        onSetDefault = {
                            send(
                                MediaControl(
                                    action = MediaActions.SYSTEM_AUDIO_DEFAULT,
                                    busName = device.name,
                                ),
                            )
                        },
                    )
                }
            }
        }
    }
}

/** One device: tap the row to make it the default, slider for volume, icon to mute. */
@Composable
private fun OutputDeviceRow(
    device: AudioOutputDevice,
    onVolume: (Double) -> Unit,
    onMute: (Boolean) -> Unit,
    onSetDefault: () -> Unit,
) {
    var volume by remember(device.name, device.volume) {
        mutableFloatStateOf(device.volume.toFloat().coerceIn(0f, 1f))
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clickable(enabled = !device.isDefault, onClick = onSetDefault)
            .padding(start = 16.dp, end = 4.dp, top = 6.dp, bottom = 6.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            RadioDot(selected = device.isDefault)
            Spacer(Modifier.width(16.dp))
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = device.description,
                    style = MaterialTheme.typography.bodyLarge,
                    fontWeight = FontWeight.Medium,
                    maxLines = 2,
                )
                Text(
                    text = if (device.isDefault) "Default output" else "Tap to use this output",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            IconButton(onClick = { onMute(!device.muted) }) {
                Icon(
                    imageVector = if (device.muted) {
                        Icons.AutoMirrored.Filled.VolumeOff
                    } else {
                        Icons.AutoMirrored.Filled.VolumeUp
                    },
                    contentDescription = if (device.muted) "Unmute" else "Mute",
                    tint = if (device.muted) accentColor() else MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 36.dp, end = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            QuavaSlider(
                value = volume,
                onValueChange = { volume = it },
                onValueChangeFinished = { onVolume(volume.toDouble()) },
                modifier = Modifier.weight(1f),
            )
            Text(
                text = "${(volume * 100).toInt()}%",
                style = MaterialTheme.typography.labelMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                textAlign = TextAlign.End,
                modifier = Modifier.width(44.dp),
            )
        }
    }
}

/** The host's app icon, or a generic speaker when none was provided. */
@Composable
private fun PlayerIcon(icon: ByteArray?, modifier: Modifier) {
    val bitmap by produceState<ImageBitmap?>(initialValue = null, key1 = icon) {
        value = if (icon == null) {
            null
        } else {
            withContext(Dispatchers.Default) {
                BitmapFactory.decodeByteArray(icon, 0, icon.size)?.asImageBitmap()
            }
        }
    }
    val decoded = bitmap
    if (decoded != null) {
        Image(bitmap = decoded, contentDescription = null, modifier = modifier)
    } else {
        Icon(Icons.Filled.Speaker, contentDescription = null, modifier = modifier)
    }
}

@Composable
private fun PlayerSelector(state: HostMediaState, onSelect: (String) -> Unit) {
    var expanded by remember { mutableStateOf(false) }
    val label = state.identity.ifBlank { "Host media" }

    Box {
        TextButton(
            onClick = { expanded = true },
            enabled = state.players.isNotEmpty(),
            shape = MaterialTheme.shapes.small,
            colors = ButtonDefaults.textButtonColors(contentColor = MaterialTheme.colorScheme.onSurface),
        ) {
            PlayerIcon(
                state.players.firstOrNull { it.isActive }?.icon,
                Modifier.size(20.dp),
            )
            Spacer(Modifier.width(8.dp))
            Text(
                label,
                style = MaterialTheme.typography.titleMedium,
                fontWeight = FontWeight.SemiBold,
            )
            Spacer(Modifier.width(4.dp))
            Icon(
                Icons.Filled.KeyboardArrowDown,
                contentDescription = "Choose player",
                modifier = Modifier.size(20.dp),
            )
        }
        DropdownMenu(expanded = expanded, onDismissRequest = { expanded = false }) {
            DropdownMenuItem(
                text = { Text("Automatic") },
                leadingIcon = { Icon(Icons.Filled.MusicNote, contentDescription = null, modifier = Modifier.size(28.dp)) },
                trailingIcon = {
                    if (!state.playerPinned) Icon(Icons.Filled.Check, contentDescription = "Selected", tint = accentColor())
                },
                onClick = { expanded = false; onSelect("") },
            )
            state.players.forEach { player ->
                DropdownMenuItem(
                    text = {
                        Column {
                            Text(player.identity)
                            if (player.playbackStatus.isNotBlank()) {
                                Text(
                                    player.playbackStatus,
                                    style = MaterialTheme.typography.labelSmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                )
                            }
                        }
                    },
                    leadingIcon = { PlayerIcon(player.icon, Modifier.size(28.dp)) },
                    trailingIcon = {
                        if (state.playerPinned && player.isActive) {
                            Icon(Icons.Filled.Check, contentDescription = "Selected", tint = accentColor())
                        }
                    },
                    onClick = { expanded = false; onSelect(player.busName) },
                )
            }
        }
    }
}

private fun nextLoop(current: String): String = when (current) {
    "None" -> "Track"
    "Track" -> "Playlist"
    else -> "None"
}

private fun formatTime(microseconds: Long): String {
    val seconds = (microseconds / 1_000_000).coerceAtLeast(0)
    return "%d:%02d".format(seconds / 60, seconds % 60)
}
