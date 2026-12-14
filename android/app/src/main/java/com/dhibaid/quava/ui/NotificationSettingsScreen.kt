package com.dhibaid.quava.ui

import android.content.Context
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.core.content.edit
import com.dhibaid.quava.service.NotificationSettings
import com.dhibaid.quava.ui.components.DropdownRow
import com.dhibaid.quava.ui.components.Group
import com.dhibaid.quava.ui.components.ListDivider
import com.dhibaid.quava.ui.components.ScreenTopBar
import com.dhibaid.quava.ui.components.SwitchRow

/**
 * The phone's own settings, grouped like the desktop app's settings page.
 * Everything here is about notifications today; new groups go below.
 */
@Composable
fun NotificationSettingsScreen(onBack: () -> Unit) {
    val context = LocalContext.current
    val prefs = remember {
        context.getSharedPreferences("quava-notification-settings", Context.MODE_PRIVATE)
    }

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

    Scaffold(
        topBar = { ScreenTopBar(title = "Settings", onBack = onBack) },
    ) { padding ->
        Column(
            modifier = Modifier
                .fillMaxSize()
                .padding(padding)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(24.dp),
        ) {
            Group(title = "Notifications sent to your computer") {
                DropdownRow(
                    title = "Silent notifications",
                    options = listOf(
                        NotificationSettings.SILENT_DROP to "Don't send",
                        NotificationSettings.SILENT_PRESERVE to "Send quietly",
                        NotificationSettings.SILENT_NORMAL to "Send normally",
                    ),
                    value = silentPolicy,
                    onChange = {
                        silentPolicy = it
                        prefs.edit { putString(NotificationSettings.SILENT_POLICY, it) }
                    },
                )
                ListDivider()
                SwitchRow(
                    title = "Skip group summaries",
                    subtitle = "Send each message, not the \"3 new messages\" summary",
                    checked = disableGroups,
                    onCheckedChange = {
                        disableGroups = it
                        prefs.edit { putBoolean("disable_group_notifications", it) }
                    },
                )
                ListDivider()
                SwitchRow(
                    title = "Use the app's icon",
                    subtitle = "Instead of the contact photo or picture",
                    checked = useAppIcon,
                    onCheckedChange = {
                        useAppIcon = it
                        prefs.edit { putBoolean("use_app_icon", it) }
                    },
                )
            }

            Group(title = "Kinds to send") {
                NotificationSettings.CATEGORIES.forEachIndexed { index, (category, label) ->
                    if (index > 0) ListDivider()
                    SwitchRow(
                        title = label,
                        checked = category !in mutedCategories,
                        onCheckedChange = { send ->
                            mutedCategories = if (send) mutedCategories - category else mutedCategories + category
                            prefs.edit {
                                putStringSet(NotificationSettings.MUTED_CATEGORIES, HashSet(mutedCategories))
                            }
                        },
                    )
                }
            }

            Group(
                title = "Apps to send",
                description = if (seenApps.isEmpty()) null else "Apps appear here after they post a notification",
            ) {
                if (seenApps.isEmpty()) {
                    Text(
                        text = "Apps appear here after they post a notification.",
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        modifier = Modifier.padding(16.dp),
                    )
                }
                seenApps.forEachIndexed { index, (pkg, label) ->
                    if (index > 0) ListDivider()
                    SwitchRow(
                        title = label,
                        subtitle = if (label == pkg) null else pkg,
                        checked = pkg !in mutedApps,
                        onCheckedChange = { send ->
                            mutedApps = if (send) mutedApps - pkg else mutedApps + pkg
                            prefs.edit { putStringSet(NotificationSettings.MUTED_APPS, HashSet(mutedApps)) }
                        },
                    )
                }
            }

            Spacer(Modifier.height(8.dp))
        }
    }
}
