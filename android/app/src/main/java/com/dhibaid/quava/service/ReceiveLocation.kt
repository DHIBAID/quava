package com.dhibaid.quava.service

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.util.Log
import androidx.core.content.edit
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow

/**
 * Where files from the computer are saved: Download/Quava by default, or a
 * folder the user picked.
 *
 * Download/Quava needs no permission on Android 10+ (MediaStore lets an app
 * add its own downloads); before that, files go to the app's own storage.
 * Any other folder needs the user to grant access to it through the system
 * folder picker, which Android remembers across restarts once taken as a
 * persistable permission. The user can revoke it in system settings; then
 * files quietly go back to the default and [State.accessLost] says why.
 */
object ReceiveLocation {
    data class State(
        /** The user has made a choice, so setup no longer asks. */
        val chosen: Boolean,
        /** The picked folder, or null for Download/Quava. */
        val folder: Uri?,
        /** What to call it on screen. */
        val label: String,
        /** A folder was picked, but Android no longer lets Quava write there. */
        val accessLost: Boolean,
    )

    private const val PREFS = "quava-files"
    private const val KEY_CHOSEN = "location_chosen"
    private const val KEY_TREE = "tree_uri"
    private const val KEY_LABEL = "tree_label"

    private val _state = MutableStateFlow(State(false, null, defaultLabel(), false))
    val state: StateFlow<State> = _state.asStateFlow()

    fun defaultLabel(): String =
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) "Download/${FileTransfers.FOLDER}"
        else "Quava's own storage"

    /** Reads the saved choice and re-checks access. Call on start and whenever the app returns to the front. */
    fun refresh(context: Context) {
        val prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        val tree = prefs.getString(KEY_TREE, null)?.let(Uri::parse)
        val writable = tree != null && hasAccess(context, tree)
        _state.value = State(
            chosen = prefs.getBoolean(KEY_CHOSEN, false),
            folder = tree,
            label = if (tree != null) prefs.getString(KEY_LABEL, null) ?: "Chosen folder" else defaultLabel(),
            accessLost = tree != null && !writable,
        )
    }

    /** The folder to write into right now, or null to use the default. */
    internal fun writableFolder(context: Context): Uri? =
        context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
            .getString(KEY_TREE, null)
            ?.let(Uri::parse)
            ?.takeIf { hasAccess(context, it) }

    /** Keeps a folder returned by the system picker (ACTION_OPEN_DOCUMENT_TREE). */
    fun useFolder(context: Context, tree: Uri) {
        val resolver = context.contentResolver
        try {
            resolver.takePersistableUriPermission(
                tree,
                Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION,
            )
        } catch (e: SecurityException) {
            Log.w("QuavaFiles", "folder access was not granted for $tree", e)
            return
        }
        val previous = savedTree(context)
        context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit {
            putBoolean(KEY_CHOSEN, true)
            putString(KEY_TREE, tree.toString())
            putString(KEY_LABEL, BrowseFolders.folderName(context, tree))
        }
        if (previous != null && previous != tree) FolderGrants.releaseIfUnused(context, previous)
        refresh(context)
    }

    /** Back to Download/Quava, giving up any folder access held. */
    fun useDefault(context: Context) {
        val previous = savedTree(context)
        context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit {
            putBoolean(KEY_CHOSEN, true)
            remove(KEY_TREE)
            remove(KEY_LABEL)
        }
        // A folder that is also shared with the computer keeps its access.
        previous?.let { FolderGrants.releaseIfUnused(context, it) }
        refresh(context)
    }

    internal fun savesTo(context: Context, tree: Uri): Boolean = savedTree(context) == tree

    private fun savedTree(context: Context): Uri? =
        context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getString(KEY_TREE, null)?.let(Uri::parse)

    private fun hasAccess(context: Context, tree: Uri): Boolean =
        context.contentResolver.persistedUriPermissions.any { it.uri == tree && it.isWritePermission }
}
