package com.dhibaid.quava.ui

import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.DocumentsContract
import android.text.format.Formatter
import android.widget.Toast
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Computer
import androidx.compose.material.icons.filled.Pause
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material.icons.filled.Download
import androidx.compose.material.icons.filled.ErrorOutline
import androidx.compose.material.icons.filled.Upload
import androidx.compose.material.icons.filled.UploadFile
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.dhibaid.quava.service.FileTransfer
import com.dhibaid.quava.service.ReceiveLocation
import com.dhibaid.quava.service.TransferDirection
import com.dhibaid.quava.service.TransferStatus
import com.dhibaid.quava.transport.PairingServer
import com.dhibaid.quava.ui.components.Group
import com.dhibaid.quava.ui.components.ListDivider
import com.dhibaid.quava.ui.components.ListRow
import com.dhibaid.quava.ui.components.ScreenTopBar
import com.dhibaid.quava.ui.theme.accentColor

/** Send files to the computer and see what is moving either way. */
@Composable
fun FilesScreen(server: PairingServer, onBack: () -> Unit, onBrowseComputer: () -> Unit = {}) {
    val state by server.state.collectAsStateWithLifecycle()
    val transfers by server.files.transfers.collectAsStateWithLifecycle()
    val context = LocalContext.current

    val pickFiles = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        if (uris.isNotEmpty()) server.files.send(uris)
    }

    val host = state.hostName ?: "your computer"
    val anyFinished = transfers.any { !it.moving }

    Scaffold(
        topBar = {
            ScreenTopBar(
                title = "Files",
                subtitle = if (state.connected) host else "Not connected",
                onBack = onBack,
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
            Group(
                title = "Send to $host",
            ) {
                ListRow(
                    title = "Choose files",
                    subtitle = if (state.connected) "Pick one or more" else "Connect to your computer first",
                    icon = Icons.Filled.UploadFile,
                    onClick = if (state.connected) ({ pickFiles.launch(arrayOf("*/*")) }) else null,
                )
            }

            Group(title = "Browse $host") {
                ListRow(
                    title = "Browse computer",
                    subtitle = if (state.connected) "Your computer's files, like a file manager" else "Connect to your computer first",
                    icon = Icons.Filled.Computer,
                    onClick = if (state.connected) onBrowseComputer else null,
                )
            }

            Group(
                title = "Transfers",
                action = if (anyFinished) {
                    { TextButton(onClick = server.files::clearFinished) { Text("Clear") } }
                } else null,
            ) {
                if (transfers.isEmpty()) {
                    ListRow(title = "Nothing yet")
                } else {
                    transfers.forEachIndexed { index, transfer ->
                        if (index > 0) ListDivider()
                        TransferRow(
                            transfer = transfer,
                            onOpen = transfer.uri
                                ?.takeIf { transfer.status == TransferStatus.DONE }
                                ?.let { { openFile(context, transfer) } },
                            onPause = { server.files.pause(transfer.id) },
                            onResume = { server.files.resume(transfer.id) },
                            onCancel = { server.files.cancel(transfer.id) },
                        )
                    }
                }
            }

            Spacer(Modifier.height(8.dp))
        }
    }
}

@Composable
private fun TransferRow(
    transfer: FileTransfer,
    onOpen: (() -> Unit)?,
    onPause: () -> Unit,
    onResume: () -> Unit,
    onCancel: () -> Unit,
) {
    val colors = MaterialTheme.colorScheme
    val context = LocalContext.current
    val failed = transfer.status == TransferStatus.FAILED ||
            (transfer.status == TransferStatus.CANCELLED && transfer.error != null)
    val moving = transfer.moving

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .then(if (onOpen != null) Modifier.clickable(onClick = onOpen) else Modifier)
            .heightIn(min = 56.dp)
            .padding(horizontal = 16.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        Icon(
            imageVector = when {
                failed -> Icons.Filled.ErrorOutline
                transfer.direction == TransferDirection.SEND -> Icons.Filled.Upload
                else -> Icons.Filled.Download
            },
            contentDescription = if (transfer.direction == TransferDirection.SEND) "Sent" else "Received",
            tint = if (failed) colors.error else accentColor(),
            modifier = Modifier.size(22.dp),
        )
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = transfer.name,
                style = MaterialTheme.typography.bodyLarge,
                fontWeight = FontWeight.Medium,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = describe(context, transfer),
                style = MaterialTheme.typography.bodySmall,
                color = if (failed) colors.error else colors.onSurfaceVariant,
            )
            if (moving) {
                Spacer(Modifier.height(6.dp))
                ProgressBar(transfer.progress, dimmed = transfer.paused)
            }
        }
        if (transfer.status == TransferStatus.ACTIVE) {
            if (transfer.paused) {
                IconButton(onClick = onResume) {
                    Icon(Icons.Filled.PlayArrow, contentDescription = "Resume")
                }
            } else {
                IconButton(onClick = onPause) {
                    Icon(Icons.Filled.Pause, contentDescription = "Pause")
                }
            }
        }
        if (moving) {
            IconButton(onClick = onCancel) {
                Icon(Icons.Filled.Close, contentDescription = "Cancel")
            }
        }
    }
}

/** The desktop app's bar: a 4dp track, filled in the accent colour. */
@Composable
private fun ProgressBar(fraction: Float, dimmed: Boolean) {
    val colors = MaterialTheme.colorScheme
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .height(4.dp)
            .clip(CircleShape)
            .background(colors.onSurface.copy(alpha = 0.2f)),
    ) {
        Box(
            modifier = Modifier
                .fillMaxWidth(fraction)
                .fillMaxHeight()
                .background(if (dimmed) colors.outline else colors.primary),
        )
    }
}

private fun describe(context: Context, transfer: FileTransfer): String {
    fun size(bytes: Long) = Formatter.formatShortFileSize(context, bytes)
    val sending = transfer.direction == TransferDirection.SEND

    return when (transfer.status) {
        TransferStatus.QUEUED -> "Waiting · ${size(transfer.size)}"
        TransferStatus.ACTIVE -> {
            val sizes = "${size(transfer.bytesDone)} of ${size(transfer.size)}"
            when {
                transfer.pausedByPeer -> "Paused on your computer · $sizes"
                transfer.paused -> "Paused · $sizes"
                transfer.bytesPerSecond > 0 ->
                    "${if (sending) "Sending" else "Receiving"} · $sizes · ${size(transfer.bytesPerSecond)}/s"
                else -> "${if (sending) "Sending" else "Receiving"} · $sizes"
            }
        }

        TransferStatus.DONE -> buildString {
            append("${if (sending) "Sent" else "Received"} · ${size(transfer.size)}")
            if (transfer.bytesPerSecond > 0) append(" · ${size(transfer.bytesPerSecond)}/s average")
        }

        TransferStatus.FAILED -> transfer.error ?: "Failed"
        TransferStatus.CANCELLED -> transfer.error ?: "Cancelled"
    }
}

/**
 * Opens the system folder picker, starting in Downloads, and keeps access to
 * whatever folder the user picks. Returns the function that opens it.
 */
@Composable
internal fun rememberFolderPicker(
    onPicked: (Context, Uri) -> Unit = ReceiveLocation::useFolder,
): () -> Unit {
    val context = LocalContext.current
    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocumentTree()) { tree ->
        if (tree != null) onPicked(context, tree)
    }
    return {
        val downloads = DocumentsContract.buildDocumentUri("com.android.externalstorage.documents", "primary:Download")
        try {
            launcher.launch(downloads)
        } catch (_: ActivityNotFoundException) {
            Toast.makeText(context, "This phone has no folder picker", Toast.LENGTH_SHORT).show()
        }
    }
}

private fun openFile(context: Context, transfer: FileTransfer) {
    val intent = Intent(Intent.ACTION_VIEW).apply {
        setDataAndType(transfer.uri, transfer.mimeType ?: "*/*")
        addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    }
    try {
        context.startActivity(intent)
    } catch (_: ActivityNotFoundException) {
        Toast.makeText(context, "No app can open this file", Toast.LENGTH_SHORT).show()
    }
}
