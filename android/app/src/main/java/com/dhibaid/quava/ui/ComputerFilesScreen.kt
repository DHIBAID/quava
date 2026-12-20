package com.dhibaid.quava.ui

import android.text.format.Formatter
import android.widget.Toast
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.InsertDriveFile
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material.icons.filled.Folder
import androidx.compose.material.icons.filled.FolderOpen
import androidx.compose.material.icons.filled.MoreVert
import androidx.compose.material.icons.filled.Search
import androidx.compose.material.icons.filled.Upload
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.dhibaid.quava.service.BrowseException
import com.dhibaid.quava.service.ComputerEntry
import com.dhibaid.quava.transport.PairingServer
import com.dhibaid.quava.ui.components.ListBox
import com.dhibaid.quava.ui.components.ScreenTopBar
import com.dhibaid.quava.ui.components.SearchField
import com.dhibaid.quava.ui.theme.accentColor
import kotlinx.coroutines.launch
import java.text.DateFormat
import java.util.Date

/**
 * A file manager for the computer's files, over the paired session. The
 * computer only answers if browsing is turned on for this phone in its
 * settings. Downloads and uploads travel as ordinary transfers, so they
 * show in Files with progress, pause and cancel.
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun ComputerFilesScreen(server: PairingServer, onBack: () -> Unit) {
    val context = LocalContext.current
    val state by server.state.collectAsStateWithLifecycle()
    val browser = server.computerFiles
    val scope = rememberCoroutineScope()

    // Null until the computer says where home is.
    var path by rememberSaveable { mutableStateOf<String?>(null) }
    var home by rememberSaveable { mutableStateOf("/") }
    var entries by remember { mutableStateOf<List<ComputerEntry>>(emptyList()) }
    var loading by remember { mutableStateOf(true) }
    var error by remember { mutableStateOf<BrowseException?>(null) }
    var reload by remember { mutableIntStateOf(0) }

    var showHidden by rememberSaveable { mutableStateOf(false) }
    var searching by rememberSaveable { mutableStateOf(false) }
    var query by rememberSaveable { mutableStateOf("") }
    var menuOpen by remember { mutableStateOf(false) }

    var renaming by remember { mutableStateOf<ComputerEntry?>(null) }
    var deleting by remember { mutableStateOf<ComputerEntry?>(null) }
    var creatingFolder by remember { mutableStateOf(false) }

    fun toast(text: String) = Toast.makeText(context, text, Toast.LENGTH_SHORT).show()

    fun go(to: String) {
        // Drop the old folder's rows now: until the new listing arrives they
        // would act on paths in the new folder.
        if (to != path) {
            entries = emptyList()
            error = null
            loading = true
        }
        path = to
        query = ""
    }

    /** Runs a change on the computer, then shows the folder again. */
    fun change(done: String, action: suspend () -> Unit) {
        scope.launch {
            try {
                action()
                toast(done)
            } catch (e: BrowseException) {
                toast(e.message ?: "That didn't work")
            }
            reload++
        }
    }

    LaunchedEffect(path, reload, state.connected) {
        loading = true
        error = null
        try {
            val current = path
            if (current == null) {
                val start = browser.roots().firstOrNull()?.name ?: "/"
                home = start
                path = start // runs this again for the listing
                return@LaunchedEffect
            }
            entries = browser.list(current)
        } catch (e: BrowseException) {
            error = e
            entries = emptyList()
        }
        loading = false
    }

    val upload = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        val target = path ?: return@rememberLauncherForActivityResult
        if (uris.isNotEmpty()) {
            server.files.send(uris, directory = target)
            toast(if (uris.size == 1) "Uploading to ${folderName(target)}" else "Uploading ${uris.size} files to ${folderName(target)}")
        }
    }

    // Back closes the search, then climbs a folder, then leaves.
    BackHandler(enabled = searching) {
        searching = false
        query = ""
    }
    BackHandler(enabled = !searching && path != null && path != "/") { go(parentOf(path!!)) }

    val shown = entries
        .filter { showHidden || !it.name.startsWith(".") }
        .filter { query.isBlank() || it.name.contains(query.trim(), ignoreCase = true) }

    Scaffold(
        topBar = {
            ScreenTopBar(
                title = path?.let(::folderName) ?: "Computer",
                subtitle = state.hostName ?: "Your computer",
                onBack = onBack,
                actions = {
                    IconButton(onClick = { upload.launch(arrayOf("*/*")) }, enabled = error == null && path != null) {
                        Icon(Icons.Filled.Upload, contentDescription = "Upload here")
                    }
                    IconButton(onClick = { searching = !searching; if (!searching) query = "" }) {
                        Icon(Icons.Filled.Search, contentDescription = "Search this folder")
                    }
                    Box {
                        IconButton(onClick = { menuOpen = true }) {
                            Icon(Icons.Filled.MoreVert, contentDescription = "More")
                        }
                        DropdownMenu(expanded = menuOpen, onDismissRequest = { menuOpen = false }) {
                            DropdownMenuItem(
                                text = { Text("New folder") },
                                enabled = error == null && path != null,
                                onClick = { menuOpen = false; creatingFolder = true },
                            )
                            DropdownMenuItem(
                                text = { Text(if (showHidden) "Hide hidden files" else "Show hidden files") },
                                onClick = { menuOpen = false; showHidden = !showHidden },
                            )
                            DropdownMenuItem(text = { Text("Refresh") }, onClick = { menuOpen = false; reload++ })
                            DropdownMenuItem(text = { Text("Go home") }, onClick = { menuOpen = false; go(home) })
                        }
                    }
                },
            )
        },
    ) { padding ->
        Column(
            modifier = Modifier
                .fillMaxSize()
                .padding(padding)
                .padding(horizontal = 16.dp, vertical = 8.dp),
        ) {
            path?.let { Breadcrumbs(it, onGo = ::go) }
            if (searching) {
                Spacer(Modifier.size(8.dp))
                SearchField(query = query, onQueryChange = { query = it }, placeholder = "Search ${path?.let(::folderName) ?: ""}")
            }
            Spacer(Modifier.size(12.dp))

            ListBox(modifier = Modifier.weight(1f)) {
                when {
                    error != null -> Message(
                        title = if (error?.code == "denied") "Browsing is off on your computer" else "Can't open this folder",
                        body = if (error?.code == "denied") {
                            "On your computer, open Quava, go to Settings, and turn on \"Let the phone browse this computer\"."
                        } else {
                            error?.message ?: ""
                        },
                        action = "Try again",
                        onAction = { reload++ },
                    )

                    loading && entries.isEmpty() -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        CircularProgressIndicator(color = accentColor())
                    }

                    else -> LazyColumn(Modifier.fillMaxSize()) {
                        if (path != "/" && query.isBlank()) {
                            item(key = "..") {
                                EntryRow(
                                    entry = ComputerEntry("..", dir = true, size = 0, modified = 0, writable = false, mode = 0),
                                    showDetails = false,
                                    onClick = { go(parentOf(path!!)) },
                                )
                            }
                        }
                        if (shown.isEmpty()) {
                            item(key = "empty") {
                                Text(
                                    text = if (query.isBlank()) "This folder is empty" else "Nothing here matches \"${query.trim()}\"",
                                    style = MaterialTheme.typography.bodyMedium,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                    textAlign = TextAlign.Center,
                                    modifier = Modifier.fillMaxWidth().padding(32.dp),
                                )
                            }
                        }
                        items(shown, key = { it.name }) { entry ->
                            var actions by remember { mutableStateOf(false) }
                            val full = childOf(path!!, entry.name)
                            Box {
                                EntryRow(
                                    entry = entry,
                                    showDetails = true,
                                    onClick = { if (entry.dir) go(full) else actions = true },
                                    onLongClick = { actions = true },
                                )
                                DropdownMenu(expanded = actions, onDismissRequest = { actions = false }) {
                                    if (entry.dir) {
                                        DropdownMenuItem(text = { Text("Open") }, onClick = { actions = false; go(full) })
                                    } else {
                                        DropdownMenuItem(
                                            text = { Text("Download to phone") },
                                            onClick = {
                                                actions = false
                                                change("Downloading ${entry.name}. Follow it in Files.") { browser.pull(full) }
                                            },
                                        )
                                    }
                                    DropdownMenuItem(text = { Text("Rename") }, onClick = { actions = false; renaming = entry })
                                    DropdownMenuItem(
                                        text = { Text("Delete", color = MaterialTheme.colorScheme.error) },
                                        onClick = { actions = false; deleting = entry },
                                    )
                                }
                            }
                        }
                    }
                }
            }
        }
    }

    renaming?.let { entry ->
        NameDialog(
            title = "Rename ${entry.name}",
            initial = entry.name,
            confirm = "Rename",
            onDismiss = { renaming = null },
            onConfirm = { name ->
                renaming = null
                val here = path ?: return@NameDialog
                change("Renamed to $name") { browser.rename(childOf(here, entry.name), childOf(here, name)) }
            },
        )
    }

    if (creatingFolder) {
        NameDialog(
            title = "New folder",
            initial = "",
            confirm = "Create",
            onDismiss = { creatingFolder = false },
            onConfirm = { name ->
                creatingFolder = false
                val here = path ?: return@NameDialog
                change("Made $name") { browser.mkdir(childOf(here, name)) }
            },
        )
    }

    deleting?.let { entry ->
        AlertDialog(
            onDismissRequest = { deleting = null },
            title = { Text("Delete ${entry.name}?") },
            text = {
                Text(
                    if (entry.dir) "The folder and everything in it are deleted from your computer. This can't be undone."
                    else "It is deleted from your computer. This can't be undone."
                )
            },
            confirmButton = {
                TextButton(onClick = {
                    deleting = null
                    val here = path ?: return@TextButton
                    change("Deleted ${entry.name}") { browser.delete(childOf(here, entry.name), entry.dir) }
                }) { Text("Delete", color = MaterialTheme.colorScheme.error) }
            },
            dismissButton = { TextButton(onClick = { deleting = null }) { Text("Cancel") } },
        )
    }
}

/** The path as tappable steps: / › home › me › Downloads. */
@Composable
private fun Breadcrumbs(path: String, onGo: (String) -> Unit) {
    val parts = path.trim('/').split('/').filter { it.isNotEmpty() }
    Row(
        modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState(Int.MAX_VALUE)),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Crumb("/", current = parts.isEmpty()) { onGo("/") }
        parts.forEachIndexed { index, name ->
            Icon(
                Icons.AutoMirrored.Filled.KeyboardArrowRight,
                contentDescription = null,
                tint = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.size(18.dp),
            )
            Crumb(name, current = index == parts.lastIndex) {
                onGo("/" + parts.take(index + 1).joinToString("/"))
            }
        }
    }
}

@Composable
private fun Crumb(label: String, current: Boolean, onClick: () -> Unit) {
    Text(
        text = label,
        style = MaterialTheme.typography.bodyMedium,
        fontWeight = if (current) FontWeight.Bold else FontWeight.Normal,
        color = if (current) MaterialTheme.colorScheme.onSurface else MaterialTheme.colorScheme.onSurfaceVariant,
        maxLines = 1,
        modifier = Modifier
            .clickable(onClick = onClick)
            .padding(horizontal = 6.dp, vertical = 6.dp),
    )
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun EntryRow(
    entry: ComputerEntry,
    showDetails: Boolean,
    onClick: () -> Unit,
    onLongClick: (() -> Unit)? = null,
) {
    val colors = MaterialTheme.colorScheme
    val context = LocalContext.current
    Column {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .combinedClickable(onClick = onClick, onLongClick = onLongClick)
                .heightIn(min = 60.dp)
                .padding(horizontal = 16.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Icon(
                imageVector = when {
                    entry.name == ".." -> Icons.Filled.FolderOpen
                    entry.dir -> Icons.Filled.Folder
                    else -> Icons.AutoMirrored.Filled.InsertDriveFile
                },
                contentDescription = if (entry.dir) "Folder" else "File",
                tint = if (entry.dir) accentColor() else colors.onSurfaceVariant,
                modifier = Modifier.size(28.dp),
            )
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = entry.name,
                    style = MaterialTheme.typography.bodyLarge,
                    fontWeight = FontWeight.Medium,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                if (showDetails) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(
                            text = entry.modeText + if (entry.dir) "" else " · ${Formatter.formatShortFileSize(context, entry.size)}",
                            style = MaterialTheme.typography.bodySmall,
                            fontFamily = FontFamily.Monospace,
                            color = colors.onSurfaceVariant,
                            modifier = Modifier.weight(1f),
                            maxLines = 1,
                        )
                        if (entry.modified > 0) {
                            Spacer(Modifier.width(8.dp))
                            Text(
                                text = DateFormat.getDateTimeInstance(DateFormat.SHORT, DateFormat.SHORT).format(Date(entry.modified)),
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.onSurfaceVariant,
                                maxLines = 1,
                            )
                        }
                    }
                }
            }
        }
        HorizontalDivider(color = colors.outlineVariant.copy(alpha = 0.12f))
    }
}

@Composable
private fun Message(title: String, body: String, action: String, onAction: () -> Unit) {
    Column(
        modifier = Modifier.fillMaxSize().padding(24.dp),
        verticalArrangement = Arrangement.Center,
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Text(title, style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.Bold, textAlign = TextAlign.Center)
        Spacer(Modifier.size(8.dp))
        Text(
            body,
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            textAlign = TextAlign.Center,
        )
        Spacer(Modifier.size(16.dp))
        Button(onClick = onAction, shape = MaterialTheme.shapes.small) { Text(action) }
    }
}

@Composable
private fun NameDialog(
    title: String,
    initial: String,
    confirm: String,
    onDismiss: () -> Unit,
    onConfirm: (String) -> Unit,
) {
    var name by remember { mutableStateOf(initial) }
    val valid = name.isNotBlank() && '/' !in name && name != "." && name != ".."
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(title) },
        text = {
            OutlinedTextField(value = name, onValueChange = { name = it }, singleLine = true, label = { Text("Name") })
        },
        confirmButton = {
            TextButton(onClick = { onConfirm(name.trim()) }, enabled = valid) { Text(confirm) }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel") } },
    )
}

private fun folderName(path: String): String = if (path == "/") "/" else path.trimEnd('/').substringAfterLast('/')

private fun parentOf(path: String): String = path.trimEnd('/').substringBeforeLast('/', "").ifEmpty { "/" }

private fun childOf(path: String, name: String): String = if (path == "/") "/$name" else "${path.trimEnd('/')}/$name"
