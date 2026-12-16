package com.dhibaid.quava.ui

import android.content.Context
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.CreateNewFolder
import androidx.compose.material.icons.filled.Folder
import androidx.compose.material.icons.filled.FolderShared
import androidx.compose.material.icons.filled.Notifications
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.TextButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.core.content.edit
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.dhibaid.quava.service.BrowseFolders
import com.dhibaid.quava.service.NotificationSettings
import com.dhibaid.quava.service.ReceiveLocation
import com.dhibaid.quava.ui.components.DropdownRow
import com.dhibaid.quava.ui.components.Group
import com.dhibaid.quava.ui.components.ListDivider
import com.dhibaid.quava.ui.components.ListRow
import com.dhibaid.quava.ui.components.ScreenTopBar
import com.dhibaid.quava.ui.components.SearchField
import com.dhibaid.quava.ui.components.SwitchRow

/** The settings sections, each its own page. */
private enum class Section(val title: String, val icon: ImageVector) {
    NOTIFICATIONS("Notifications", Icons.Filled.Notifications),
    FILES("Files", Icons.Filled.Folder),
}

/** The groups within a section's page, in the order they appear. */
private enum class SettingGroup(
    val section: Section,
    val title: String?,
    val description: String? = null,
    /** Shown in place of the rows when the group has none. */
    val empty: String? = null,
) {
    NOTIFICATION_GENERAL(Section.NOTIFICATIONS, null),
    KINDS(Section.NOTIFICATIONS, "Kinds to send"),
    APPS(
        Section.NOTIFICATIONS, "Apps to send",
        description = "Apps appear here after they post a notification.",
        empty = "No apps yet",
    ),
    SAVE_LOCATION(Section.FILES, null, description = "Receiving Folder"),
    SHARED(Section.FILES, null, description = "Shared Folders"),
}

/**
 * One setting: where it lives, the words it can be found by, and the row
 * that changes it. Search shows the very same row, so a setting found by
 * searching can be changed right there.
 */
private class Setting(
    val group: SettingGroup,
    val title: String,
    val subtitle: String? = null,
    val keywords: String = "",
    val row: @Composable () -> Unit,
) {
    val section: Section get() = group.section

    fun matches(words: List<String>): Boolean {
        val text = "$title ${subtitle.orEmpty()} $keywords ${section.title} ${group.title.orEmpty()}".lowercase()
        return words.all { it in text }
    }
}

/**
 * The phone's own settings: a search bar over a list of sections. Search
 * finds single settings across every section; inside a section it narrows
 * that section (the app list in particular gets long).
 */
@Composable
fun SettingsScreen(onBack: () -> Unit) {
    val context = LocalContext.current
    val prefs = remember {
        context.getSharedPreferences("quava-notification-settings", Context.MODE_PRIVATE)
    }

    val saveLocation by ReceiveLocation.state.collectAsStateWithLifecycle()
    val pickSaveFolder = rememberFolderPicker()
    LaunchedEffect(Unit) {
        ReceiveLocation.refresh(context)
        BrowseFolders.refresh(context)
    }
    val sharedFolders by BrowseFolders.state.collectAsStateWithLifecycle()
    val pickSharedFolder = rememberFolderPicker(BrowseFolders::add)

    var disableGroups by remember { mutableStateOf(prefs.getBoolean("disable_group_notifications", false)) }
    var useAppIcon by remember { mutableStateOf(prefs.getBoolean("use_app_icon", false)) }
    var silentPolicy by remember {
        mutableStateOf(
            prefs.getString(NotificationSettings.SILENT_POLICY, NotificationSettings.SILENT_DROP)
                ?: NotificationSettings.SILENT_DROP,
        )
    }
    var mutedCategories by remember {
        mutableStateOf(prefs.getStringSet(NotificationSettings.MUTED_CATEGORIES, emptySet()).orEmpty().toSet())
    }
    var mutedApps by remember {
        mutableStateOf(prefs.getStringSet(NotificationSettings.MUTED_APPS, emptySet()).orEmpty().toSet())
    }
    // "package<TAB>label", sorted by label.
    val seenApps = remember {
        prefs.getStringSet(NotificationSettings.SEEN_APPS, emptySet()).orEmpty()
            .map { it.substringBefore('\t') to it.substringAfter('\t', it) }
            .sortedBy { it.second.lowercase() }
    }

    var sectionName by rememberSaveable { mutableStateOf<String?>(null) }
    val section = sectionName?.let(Section::valueOf)
    var query by rememberSaveable { mutableStateOf("") }

    // Back clears a search first, then leaves a section, then the screen
    // (MainActivity's own handler, which these take precedence over).
    BackHandler(enabled = query.isNotEmpty()) { query = "" }
    BackHandler(enabled = query.isEmpty() && section != null) { sectionName = null }

    val silentLabels = listOf(
        NotificationSettings.SILENT_DROP to "Don't send",
        NotificationSettings.SILENT_PRESERVE to "Send quietly",
        NotificationSettings.SILENT_NORMAL to "Send normally",
    )

    val settings = buildList {
        add(Setting(SettingGroup.NOTIFICATION_GENERAL, "Silent notifications", keywords = "quiet mute sound") {
            DropdownRow(
                title = "Silent notifications",
                options = silentLabels,
                value = silentPolicy,
                onChange = {
                    silentPolicy = it
                    prefs.edit { putString(NotificationSettings.SILENT_POLICY, it) }
                },
            )
        })
        add(Setting(
            SettingGroup.NOTIFICATION_GENERAL, "Skip group summaries",
            "Send each message, not the \"3 new messages\" summary", keywords = "bundle grouped",
        ) {
            SwitchRow(
                title = "Skip group summaries",
                subtitle = "Send each message, not the \"3 new messages\" summary",
                checked = disableGroups,
                onCheckedChange = {
                    disableGroups = it
                    prefs.edit { putBoolean("disable_group_notifications", it) }
                },
            )
        })
        add(Setting(
            SettingGroup.NOTIFICATION_GENERAL, "Use the app's icon",
            "Instead of the contact photo or picture", keywords = "image avatar picture",
        ) {
            SwitchRow(
                title = "Use the app's icon",
                subtitle = "Instead of the contact photo or picture",
                checked = useAppIcon,
                onCheckedChange = {
                    useAppIcon = it
                    prefs.edit { putBoolean("use_app_icon", it) }
                },
            )
        })
        for ((category, label) in NotificationSettings.CATEGORIES) {
            add(Setting(SettingGroup.KINDS, label, keywords = "category $category") {
                SwitchRow(
                    title = label,
                    checked = category !in mutedCategories,
                    onCheckedChange = { send ->
                        mutedCategories = if (send) mutedCategories - category else mutedCategories + category
                        prefs.edit { putStringSet(NotificationSettings.MUTED_CATEGORIES, HashSet(mutedCategories)) }
                    },
                )
            })
        }
        for ((pkg, label) in seenApps) {
            add(Setting(SettingGroup.APPS, label, if (label == pkg) null else pkg, keywords = "app") {
                SwitchRow(
                    title = label,
                    subtitle = if (label == pkg) null else pkg,
                    checked = pkg !in mutedApps,
                    onCheckedChange = { send ->
                        mutedApps = if (send) mutedApps - pkg else mutedApps + pkg
                        prefs.edit { putStringSet(NotificationSettings.MUTED_APPS, HashSet(mutedApps)) }
                    },
                )
            })
        }
        val saveSubtitle = if (saveLocation.accessLost) {
            "No access to ${saveLocation.label} anymore; using ${ReceiveLocation.defaultLabel()}"
        } else {
            saveLocation.label
        }
        add(Setting(
            SettingGroup.SAVE_LOCATION, "Save files from your computer to", saveSubtitle,
            keywords = "folder download location directory receive storage",
        ) {
            ListRow(
                title = "Save files from your computer to",
                subtitle = saveSubtitle,
                icon = Icons.Filled.Folder,
                onClick = pickSaveFolder,
                trailing = if (saveLocation.folder != null) {
                    { TextButton(onClick = { ReceiveLocation.useDefault(context) }) { Text("Default") } }
                } else null,
            )
        })
        for (folder in sharedFolders) {
            val access = when {
                folder.accessLost -> "No access anymore; your computer can't see it"
                folder.writable -> "Your computer can open and change files here"
                else -> "Your computer can open files here"
            }
            add(Setting(SettingGroup.SHARED, folder.name, access, keywords = "shared browse mount computer") {
                ListRow(
                    title = folder.name,
                    subtitle = access,
                    icon = Icons.Filled.FolderShared,
                    trailing = {
                        TextButton(onClick = { BrowseFolders.remove(context, folder.uri) }) { Text("Stop sharing") }
                    },
                )
            })
        }
        add(Setting(
            SettingGroup.SHARED, "Share a folder",
            "It shows up in your computer's file manager, under Phones",
            keywords = "browse mount computer file manager add",
        ) {
            ListRow(
                title = "Share a folder",
                subtitle = "It shows up in your computer's file manager, under Phones",
                icon = Icons.Filled.CreateNewFolder,
                onClick = pickSharedFolder,
            )
        })
    }

    val words = query.trim().lowercase().split(Regex("\\s+")).filter { it.isNotEmpty() }

    Scaffold(
        topBar = {
            ScreenTopBar(
                title = section?.title ?: "Settings",
                onBack = {
                    if (section != null) {
                        sectionName = null
                        query = ""
                    } else {
                        onBack()
                    }
                },
            )
        },
    ) { padding ->
        Column(
            modifier = Modifier
                .fillMaxSize()
                .padding(padding)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(24.dp),
        ) {
            SearchField(
                query = query,
                onQueryChange = { query = it },
                placeholder = if (section == null) "Search settings" else "Search ${section.title.lowercase()}",
            )

            val scope = if (section == null) settings else settings.filter { it.section == section }
            when {
                words.isNotEmpty() -> {
                    val found = scope.filter { it.matches(words) }
                    if (found.isEmpty()) {
                        Group(title = null) {
                            ListRow(title = "Nothing matches \"${query.trim()}\"", subtitle = "Try another word.")
                        }
                    }
                    // Results keep where they live, so it's clear where to find them again.
                    for ((group, items) in found.groupBy { it.group }.toSortedMap()) {
                        val heading = when {
                            section != null -> group.title
                            group.title == null -> group.section.title
                            else -> "${group.section.title} › ${group.title}"
                        }
                        SettingsGroup(title = heading, items = items)
                    }
                }

                section == null -> Group(title = null) {
                    Section.entries.forEachIndexed { index, entry ->
                        if (index > 0) ListDivider()
                        ListRow(
                            title = entry.title,
                            icon = entry.icon,
                            onClick = { sectionName = entry.name },
                        )
                    }
                }

                else -> for (group in SettingGroup.entries.filter { it.section == section }) {
                    val items = scope.filter { it.group == group }
                    if (items.isEmpty()) {
                        if (group.empty != null) {
                            Group(title = group.title) {
                                ListRow(title = group.empty, subtitle = group.description)
                            }
                        }
                    } else {
                        SettingsGroup(title = group.title, items = items, description = group.description)
                    }
                }
            }

            Spacer(Modifier.height(8.dp))
        }
    }
}

@Composable
private fun SettingsGroup(title: String?, items: List<Setting>, description: String? = null) {
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        // A section page has no heading of its own (the top bar names it),
        // but may still need a line of explanation above its rows.
        if (title == null && description != null) {
            Text(
                text = description,
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(horizontal = 4.dp),
            )
        }
        Group(title = title, description = if (title != null) description else null) {
            items.forEachIndexed { index, setting ->
                if (index > 0) ListDivider()
                setting.row()
            }
        }
    }
}
