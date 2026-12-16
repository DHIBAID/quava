package com.dhibaid.quava.service

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.DocumentsContract
import android.util.Log
import androidx.core.content.edit
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow

/**
 * The folders this phone lets the paired computer open, which the computer
 * mounts as a folder of its own. Each one is granted by the user through the
 * system folder picker - nothing is shared until they pick it - and the
 * grant is kept as a persistable permission. The names are what the computer
 * sees as top-level folders, so they are kept unique.
 */
object BrowseFolders {
    data class Folder(
        val uri: Uri,
        val name: String,
        val writable: Boolean,
        /** Access was revoked in system settings; the computer no longer sees it. */
        val accessLost: Boolean,
    )

    private const val PREFS = "quava-files"
    private const val KEY = "shared_trees" // entries "uri\tname"

    private val _state = MutableStateFlow<List<Folder>>(emptyList())
    val state: StateFlow<List<Folder>> = _state.asStateFlow()

    fun refresh(context: Context) {
        val granted = context.contentResolver.persistedUriPermissions.associateBy { it.uri }
        _state.value = saved(context).map { (uri, name) ->
            val permission = granted[uri]
            Folder(
                uri = uri,
                name = name,
                writable = permission?.isWritePermission == true,
                accessLost = permission?.isReadPermission != true,
            )
        }.sortedBy { it.name.lowercase() }
    }

    /** Folders the computer can open right now. */
    internal fun usable(context: Context): List<Folder> {
        refresh(context)
        return _state.value.filterNot { it.accessLost }
    }

    /** Shares a folder returned by the system picker (ACTION_OPEN_DOCUMENT_TREE). */
    fun add(context: Context, tree: Uri) {
        try {
            context.contentResolver.takePersistableUriPermission(
                tree,
                Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION,
            )
        } catch (e: SecurityException) {
            Log.w("QuavaFiles", "folder access was not granted for $tree", e)
            return
        }
        val current = saved(context)
        if (current.any { it.first == tree }) {
            refresh(context)
            return
        }
        val taken = current.map { it.second.lowercase() }.toSet()
        val base = folderName(context, tree)
        var name = base
        var n = 2
        while (name.lowercase() in taken) name = "$base (${n++})"
        save(context, current + (tree to name))
        refresh(context)
    }

    /** Stops sharing a folder, giving up its access unless Quava still saves into it. */
    fun remove(context: Context, tree: Uri) {
        save(context, saved(context).filterNot { it.first == tree })
        FolderGrants.releaseIfUnused(context, tree)
        refresh(context)
    }

    internal fun isShared(context: Context, tree: Uri): Boolean = saved(context).any { it.first == tree }

    private fun saved(context: Context): List<Pair<Uri, String>> =
        context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
            .getStringSet(KEY, emptySet()).orEmpty()
            .mapNotNull { entry ->
                val uri = entry.substringBefore('\t').takeIf { it.isNotEmpty() } ?: return@mapNotNull null
                Uri.parse(uri) to entry.substringAfter('\t', "Folder")
            }

    private fun save(context: Context, folders: List<Pair<Uri, String>>) {
        context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit {
            putStringSet(KEY, folders.map { "${it.first}\t${it.second}" }.toSet())
        }
    }

    internal fun folderName(context: Context, tree: Uri): String {
        val document = DocumentsContract.buildDocumentUriUsingTree(tree, DocumentsContract.getTreeDocumentId(tree))
        return runCatching {
            context.contentResolver.query(
                document, arrayOf(DocumentsContract.Document.COLUMN_DISPLAY_NAME), null, null, null,
            )?.use { if (it.moveToFirst()) it.getString(0) else null }
        }.getOrNull()?.replace('/', '-')?.takeIf { it.isNotBlank() } ?: "Folder"
    }
}

/** Folder access shared by the save location and the shared folders. */
internal object FolderGrants {
    /** Gives up access to a folder neither feature uses any more. */
    fun releaseIfUnused(context: Context, tree: Uri) {
        if (BrowseFolders.isShared(context, tree) || ReceiveLocation.savesTo(context, tree)) return
        runCatching {
            context.contentResolver.releasePersistableUriPermission(
                tree,
                Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION,
            )
        }
    }
}
