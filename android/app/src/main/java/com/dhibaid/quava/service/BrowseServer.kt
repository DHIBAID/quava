package com.dhibaid.quava.service

import android.content.ContentResolver
import android.content.Context
import android.database.Cursor
import android.net.Uri
import android.os.ParcelFileDescriptor
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import android.util.Log
import android.webkit.MimeTypeMap
import com.dhibaid.quava.protocol.PairingProtocol
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.launch
import java.io.FileInputStream
import java.io.FileNotFoundException
import java.io.FileOutputStream
import java.nio.ByteBuffer
import java.nio.channels.FileChannel
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicLong

/**
 * Answers the computer's requests to read and change the folders in
 * [BrowseFolders] (the daemon mounts them; see protocol.MessageFTFileOp).
 *
 * Requests are independent and arrive many at a time - a file manager lists
 * folders and reads thumbnails in parallel - so they are answered by a few
 * workers off the session reader, which must keep reading. Paths are
 * "/<shared folder name>/<path within it>". Folders are reached through the
 * storage access framework, which only knows documents by ID, so the
 * path-to-ID walk is cached and dropped wherever something changes.
 */
internal class BrowseServer(
    context: Context,
    scope: CoroutineScope,
    private val protocol: PairingProtocol,
) : PairingProtocol.BrowsePeer {
    private val appContext = context.applicationContext
    private val resolver: ContentResolver = appContext.contentResolver
    private val requests = Channel<Pair<PairingProtocol.RuntimeSession, PairingProtocol.Message>>(QUEUE)

    private class Root(val tree: Uri, val name: String, val writable: Boolean)

    /** A resolved path: the shared folder it is in, and its document. */
    private class Doc(val root: Root, val id: String) {
        val uri: Uri get() = DocumentsContract.buildDocumentUriUsingTree(root.tree, id)
    }

    /** An open file, and the shared folder ([tree]) it was opened through. */
    private class Open(val pfd: ParcelFileDescriptor, val writable: Boolean, val tree: Uri) {
        val reader: FileChannel by lazy { FileInputStream(pfd.fileDescriptor).channel }
        val writer: FileChannel by lazy { FileOutputStream(pfd.fileDescriptor).channel }
    }

    private val handles = ConcurrentHashMap<Long, Open>()
    private val nextHandle = AtomicLong()
    private val ids = ConcurrentHashMap<String, String>() // idKey(tree, path) -> document ID

    /** Guards [handles] registration against [onSessionEnded] and stopped shares. */
    private val lock = Any()

    /** Bumped when a session ends; a request from an older one can't register a handle. */
    private var epoch = 0L

    private class Failure(val code: String, message: String) : Exception(message)

    init {
        repeat(WORKERS) {
            scope.launch(Dispatchers.IO) {
                for ((session, message) in requests) answer(session, message)
            }
        }
        // A folder that stops being shared takes its open files with it, even
        // when Android keeps its permission for the receive location.
        scope.launch(Dispatchers.IO) {
            BrowseFolders.state.collect { folders ->
                val shared = folders.filterNot { it.accessLost }.map { it.uri }.toSet()
                closeHandles { it.tree !in shared }
                ids.keys.removeIf { key -> shared.none { key.startsWith("${it}$ID_SEPARATOR") } }
            }
        }
    }

    override fun onRequest(session: PairingProtocol.RuntimeSession, message: PairingProtocol.Message) {
        if (!requests.trySend(session to message).isSuccess) {
            reply(session, message, failure(CODE_BUSY, "the phone is busy; try again"))
        }
    }

    /** Handles belong to one session; they are gone once it is. */
    fun onSessionEnded() {
        synchronized(lock) { epoch++ }
        closeHandles { true }
        ids.clear()
    }

    private fun closeHandles(predicate: (Open) -> Boolean) {
        val closing = synchronized(lock) {
            handles.entries.filter { predicate(it.value) }.onEach { handles.remove(it.key) }.map { it.value }
        }
        for (open in closing) runCatching { open.pfd.close() }
    }

    private fun answer(session: PairingProtocol.RuntimeSession, message: PairingProtocol.Message) {
        val epoch = synchronized(lock) { epoch }
        val payload = try {
            if (message.type == PairingProtocol.FT_READ) read(message.payload) else fileOp(message.payload, epoch)
        } catch (e: Failure) {
            failure(e.code, e.message)
        } catch (e: FileNotFoundException) {
            failure(CODE_NOT_FOUND, e.message)
        } catch (e: SecurityException) {
            failure(CODE_DENIED, "the phone no longer allows access to this folder")
        } catch (e: UnsupportedOperationException) {
            failure(CODE_UNSUPPORTED, e.message)
        } catch (e: Exception) {
            Log.w(TAG, "browse request failed", e)
            failure(CODE_IO, e.message)
        }
        reply(session, message, payload)
    }

    private fun reply(
        session: PairingProtocol.RuntimeSession,
        message: PairingProtocol.Message,
        payload: Map<Int, Any?>
    ) {
        runCatching { protocol.sendBrowseReply(session, message, payload) }
            .onFailure { Log.w(TAG, "could not answer a browse request", it) }
    }

    private fun failure(code: String, reason: String?) =
        mapOf(ACK_OK to false, ACK_CODE to code, ACK_REASON to (reason ?: code))

    private fun ok(result: Any? = null): Map<Int, Any?> =
        if (result == null) mapOf(ACK_OK to true) else mapOf(ACK_OK to true, ACK_RESULT to result)

    // ---- Operations -----------------------------------------------------------------

    private fun read(p: Map<Int, Any?>): Map<Int, Any?> {
        val open = handle(p)
        val offset = long(p, KEY_OFFSET)
        val length = long(p, KEY_LENGTH).toInt().coerceIn(0, CHUNK)
        val buffer = ByteBuffer.allocate(length)
        while (buffer.hasRemaining()) {
            if (open.reader.read(buffer, offset + buffer.position()) < 0) break
        }
        return mapOf(ACK_OK to true, ACK_DATA to buffer.array().copyOf(buffer.position()))
    }

    private fun fileOp(p: Map<Int, Any?>, epoch: Long): Map<Int, Any?> = when (val op = p[KEY_OP] as? String) {
        "roots" -> ok(roots().map { root ->
            mapOf(ENTRY_NAME to root.name, ENTRY_DIR to true, ENTRY_WRITABLE to root.writable)
        })

        "list" -> {
            val dir = resolve(path(p))
            if (!isDir(dir)) throw Failure(CODE_NOT_DIR, "not a folder")
            ok(children(dir).map { it.second })
        }

        "stat" -> ok(entry(resolve(path(p))))

        "open" -> {
            val doc = resolve(path(p))
            if (isDir(doc)) throw Failure(CODE_IS_DIR, "is a folder")
            val mode = when (p[KEY_MODE] as? String) {
                "rw" -> "rw"
                "rwt" -> "rwt"
                else -> "r"
            }
            if (mode != "r" && !doc.root.writable) throw Failure(CODE_READ_ONLY, "this folder is shared read-only")
            ok(open(doc.uri, mode, doc.root, epoch))
        }

        "create" -> {
            val path = path(p)
            val (parent, name) = parentOf(path)
            if (!parent.root.writable) throw Failure(CODE_READ_ONLY, "this folder is shared read-only")
            val mime = MimeTypeMap.getSingleton().getMimeTypeFromExtension(name.substringAfterLast('.', "").lowercase())
                ?: "application/octet-stream"
            val created = create(parent, path, name, mime)
            ok(open(created, "rw", parent.root, epoch))
        }

        "write" -> {
            val open = handle(p)
            if (!open.writable) throw Failure(CODE_READ_ONLY, "opened for reading")
            val data = p[KEY_DATA] as? ByteArray ?: throw Failure(CODE_IO, "no data")
            val buffer = ByteBuffer.wrap(data)
            val offset = long(p, KEY_OFFSET)
            while (buffer.hasRemaining()) open.writer.write(buffer, offset + buffer.position())
            ok(data.size.toLong())
        }

        "close" -> {
            synchronized(lock) { handles.remove(long(p, KEY_HANDLE)) }?.let { runCatching { it.pfd.close() } }
            ok()
        }

        "mkdir" -> {
            val path = path(p)
            val (parent, name) = parentOf(path)
            if (!parent.root.writable) throw Failure(CODE_READ_ONLY, "this folder is shared read-only")
            create(parent, path, name, Document.MIME_TYPE_DIR)
            ok()
        }

        "delete" -> {
            val path = path(p)
            val doc = resolve(path)
            if (isTop(path)) throw Failure(CODE_DENIED, "stop sharing the folder on the phone instead")
            if (!doc.root.writable) throw Failure(CODE_READ_ONLY, "this folder is shared read-only")
            if (isDir(doc) && children(doc).isNotEmpty()) throw Failure(CODE_NOT_EMPTY, "the folder is not empty")
            if (!DocumentsContract.deleteDocument(resolver, doc.uri)) throw Failure(
                CODE_IO,
                "the phone could not delete it"
            )
            forget(doc.root, path)
            ok()
        }

        "rename" -> {
            rename(path(p), p[KEY_TARGET] as? String ?: throw Failure(CODE_IO, "no target"))
            ok()
        }

        "truncate" -> {
            val doc = resolve(path(p))
            if (!doc.root.writable) throw Failure(CODE_READ_ONLY, "this folder is shared read-only")
            val size = long(p, KEY_SIZE)
            resolver.openFileDescriptor(doc.uri, "rw")?.use { pfd ->
                FileOutputStream(pfd.fileDescriptor).channel.use { channel ->
                    if (channel.size() > size) channel.truncate(size)
                    else if (channel.size() < size) channel.write(ByteBuffer.wrap(byteArrayOf(0)), size - 1)
                }
            } ?: throw Failure(CODE_IO, "could not open the file")
            ok()
        }

        else -> throw Failure(CODE_UNSUPPORTED, "unknown operation $op")
    }

    /**
     * Creates [name] in [parent], refusing a name that is taken: some
     * providers pick a free name ("report (1).txt") instead of failing.
     */
    private fun create(parent: Doc, path: String, name: String, mime: String): Uri {
        forget(parent.root, path) // look at the folder as it is now, not the cache
        if (exists(path)) throw Failure(CODE_EXISTS, "already exists")
        val created = DocumentsContract.createDocument(resolver, parent.uri, mime, name)
            ?: throw Failure(CODE_IO, "the folder refused it")
        if (nameOf(created) != name) {
            runCatching { DocumentsContract.deleteDocument(resolver, created) }
            throw Failure(CODE_EXISTS, "already exists")
        }
        ids[idKey(parent.root, path)] = DocumentsContract.getDocumentId(created)
        return created
    }

    private fun exists(path: String): Boolean = try {
        resolve(path)
        true
    } catch (e: Failure) {
        if (e.code == CODE_NOT_FOUND) false else throw e
    }

    private fun rename(from: String, to: String) {
        if (isTop(from) || isTop(to)) throw Failure(CODE_DENIED, "shared folders are renamed on the phone")
        val (fromParent, _) = parentOf(from)
        val (toParent, toName) = parentOf(to)
        if (fromParent.root.tree != toParent.root.tree) {
            // Different shared folders: the kernel turns this into copy-and-delete.
            throw Failure(CODE_CROSS_FOLDER, "between shared folders")
        }
        val root = fromParent.root
        if (!root.writable) throw Failure(CODE_READ_ONLY, "this folder is shared read-only")
        val doc = resolve(from)
        forget(root, to)
        val existing = try {
            resolve(to)
        } catch (e: Failure) {
            if (e.code == CODE_NOT_FOUND) null else throw e
        }
        if (existing != null) {
            if (existing.id == doc.id) return // renaming a file onto itself
            if (isDir(existing) && children(existing).isNotEmpty()) throw Failure(
                CODE_NOT_EMPTY,
                "the target folder is not empty"
            )
        }

        var uri = doc.uri
        if (fromParent.id != toParent.id) {
            // Move first, so a refused move leaves the target alone. A same-named
            // target would block the move, so step aside under a temporary name.
            val originalName = nameOf(uri)
            val stepAside = existing != null && originalName == toName
            if (stepAside) {
                uri = DocumentsContract.renameDocument(resolver, uri, ".quava-rename-${nextHandle.incrementAndGet()}")
                    ?: throw Failure(CODE_IO, "could not rename")
            }
            val moved = try {
                DocumentsContract.moveDocument(resolver, uri, fromParent.uri, toParent.uri)
            } catch (_: UnsupportedOperationException) {
                null
            } catch (e: Exception) {
                if (stepAside) runCatching { DocumentsContract.renameDocument(resolver, uri, originalName!!) }
                throw e
            }
            if (moved == null) {
                if (stepAside) runCatching { DocumentsContract.renameDocument(resolver, uri, originalName!!) }
                forget(root, from)
                throw Failure(CODE_CROSS_FOLDER, "this storage can't move files; copying instead")
            }
            uri = moved
        }
        // A rename replaces what is at the target, as on any disk. Move the target
        // aside first and only delete it once the rename has taken its place, so a
        // failed rename puts it back instead of losing it.
        val replaced = existing?.let {
            forget(root, to)
            DocumentsContract.renameDocument(resolver, it.uri, ".quava-replaced-${nextHandle.incrementAndGet()}")
                ?: throw Failure(CODE_IO, "could not replace the target")
        }
        try {
            if (nameOf(uri) != toName) {
                uri = DocumentsContract.renameDocument(resolver, uri, toName)
                    ?: throw Failure(CODE_IO, "could not rename")
            }
        } catch (e: Exception) {
            if (replaced != null) runCatching { DocumentsContract.renameDocument(resolver, replaced, toName) }
            throw e
        }
        if (replaced != null && !runCatching {
                DocumentsContract.deleteDocument(
                    resolver,
                    replaced
                )
            }.getOrDefault(false)) {
            Log.w(TAG, "rename: left the replaced file behind as ${nameOf(replaced)}")
        }
        forget(root, from)
        forget(root, to)
    }

    // ---- Paths ----------------------------------------------------------------------

    private fun roots(): List<Root> = BrowseFolders.usable(appContext).map { Root(it.uri, it.name, it.writable) }

    private fun isTop(path: String) = path.trim('/').split('/').size <= 1

    private fun resolve(path: String): Doc {
        val parts = path.trim('/').split('/').filter { it.isNotEmpty() }
        if (parts.isEmpty()) throw Failure(CODE_NOT_DIR, "the top level only lists shared folders")
        val root =
            roots().firstOrNull { it.name == parts[0] } ?: throw Failure(CODE_NOT_FOUND, "no shared folder ${parts[0]}")
        var id = DocumentsContract.getTreeDocumentId(root.tree)
        var walked = "/" + parts[0]
        for (name in parts.drop(1)) {
            walked += "/$name"
            id = ids[idKey(root, walked)] ?: run {
                val parent = Doc(root, id)
                children(parent).firstOrNull { it.second[ENTRY_NAME] == name }?.first
                    ?.also { ids[idKey(root, walked)] = it }
                    ?: throw Failure(CODE_NOT_FOUND, "no such file")
            }
        }
        return Doc(root, id)
    }

    private fun parentOf(path: String): Pair<Doc, String> {
        val trimmed = path.trimEnd('/')
        val name = trimmed.substringAfterLast('/')
        if (name.isEmpty() || isTop(trimmed)) throw Failure(CODE_DENIED, "only the phone adds shared folders")
        val parent = resolve(trimmed.substringBeforeLast('/'))
        if (!isDir(parent)) throw Failure(CODE_NOT_DIR, "not a folder")
        return parent to name
    }

    /**
     * Cached IDs are keyed by the shared folder's tree too: a different folder
     * shared later under the same name must not reach the old one's files.
     */
    private fun idKey(root: Root, path: String) = "${root.tree}$ID_SEPARATOR$path"

    /** Drops cached IDs at and under a path that changed. */
    private fun forget(root: Root, path: String) {
        val key = idKey(root, path)
        ids.keys.removeIf { it == key || it.startsWith("$key/") }
    }

    private fun children(dir: Doc): List<Pair<String, Map<Int, Any?>>> {
        val uri = DocumentsContract.buildChildDocumentsUriUsingTree(dir.root.tree, dir.id)
        return resolver.query(uri, COLUMNS, null, null, null)?.use { cursor ->
            buildList {
                while (cursor.moveToNext()) add(cursor.getString(0) to entry(cursor, dir.root))
            }
        } ?: emptyList()
    }

    private fun entry(doc: Doc): Map<Int, Any?> =
        resolver.query(doc.uri, COLUMNS, null, null, null)?.use { cursor ->
            if (cursor.moveToFirst()) entry(cursor, doc.root) else null
        } ?: throw Failure(CODE_NOT_FOUND, "no such file")

    private fun entry(cursor: Cursor, root: Root): Map<Int, Any?> {
        val dir = cursor.getString(2) == Document.MIME_TYPE_DIR
        val flags = cursor.getInt(5)
        val writable = root.writable && if (dir) {
            flags and Document.FLAG_DIR_SUPPORTS_CREATE != 0
        } else {
            flags and Document.FLAG_SUPPORTS_WRITE != 0
        }
        return mapOf(
            ENTRY_NAME to cursor.getString(1),
            ENTRY_DIR to dir,
            ENTRY_SIZE to if (cursor.isNull(3)) 0L else cursor.getLong(3),
            ENTRY_MODIFIED to if (cursor.isNull(4)) 0L else cursor.getLong(4),
            ENTRY_WRITABLE to writable,
        )
    }

    private fun isDir(doc: Doc): Boolean = resolver.getType(doc.uri) == Document.MIME_TYPE_DIR

    private fun nameOf(uri: Uri): String? =
        resolver.query(uri, arrayOf(Document.COLUMN_DISPLAY_NAME), null, null, null)
            ?.use { if (it.moveToFirst()) it.getString(0) else null }

    private fun open(uri: Uri, mode: String, root: Root, epoch: Long): Long {
        val pfd = resolver.openFileDescriptor(uri, mode) ?: throw Failure(CODE_IO, "could not open the file")
        // Opening can be slow; the session or the share may have ended meanwhile.
        synchronized(lock) {
            if (epoch == this.epoch && BrowseFolders.isShared(appContext, root.tree)) {
                val handle = nextHandle.incrementAndGet()
                handles[handle] = Open(pfd, writable = mode != "r", tree = root.tree)
                return handle
            }
        }
        runCatching { pfd.close() }
        throw Failure(CODE_DENIED, "this folder is no longer shared")
    }

    /** An open file, as long as the folder it is in is still shared. */
    private fun handle(p: Map<Int, Any?>): Open {
        val id = long(p, KEY_HANDLE)
        val open = handles[id] ?: throw Failure(CODE_NOT_FOUND, "the file is no longer open")
        if (!BrowseFolders.isShared(appContext, open.tree)) {
            closeHandles { it === open }
            throw Failure(CODE_DENIED, "this folder is no longer shared")
        }
        return open
    }

    private fun path(p: Map<Int, Any?>): String = p[KEY_PATH] as? String ?: throw Failure(CODE_IO, "no path")

    private fun long(p: Map<Int, Any?>, key: Int): Long = (p[key] as? Number)?.toLong() ?: 0L

    companion object {
        private const val TAG = "QuavaBrowse"
        private const val WORKERS = 4
        private const val QUEUE = 64
        private const val CHUNK = 32 * 1024
        private const val ID_SEPARATOR = '\u0000'

        // Keys, codes and entry fields: protocol.BrowseKey*, BrowseAck*,
        // BrowseEntry* and models.BrowseErr* on the daemon.
        private const val KEY_OP = 0
        private const val KEY_PATH = 1
        private const val KEY_HANDLE = 2
        private const val KEY_OFFSET = 3
        private const val KEY_LENGTH = 4
        private const val KEY_DATA = 5
        private const val KEY_TARGET = 6
        private const val KEY_MODE = 7
        private const val KEY_SIZE = 8

        private const val ACK_OK = 0
        private const val ACK_REASON = 1
        private const val ACK_CODE = 2
        private const val ACK_RESULT = 3
        private const val ACK_DATA = 4

        private const val ENTRY_NAME = 0
        private const val ENTRY_DIR = 1
        private const val ENTRY_SIZE = 2
        private const val ENTRY_MODIFIED = 3
        private const val ENTRY_WRITABLE = 4

        private const val CODE_NOT_FOUND = "notfound"
        private const val CODE_EXISTS = "exists"
        private const val CODE_NOT_DIR = "notdir"
        private const val CODE_IS_DIR = "isdir"
        private const val CODE_NOT_EMPTY = "notempty"
        private const val CODE_DENIED = "denied"
        private const val CODE_READ_ONLY = "readonly"
        private const val CODE_CROSS_FOLDER = "crossfolder"
        private const val CODE_UNSUPPORTED = "unsupported"
        private const val CODE_BUSY = "busy"
        private const val CODE_IO = "io"

        private val COLUMNS = arrayOf(
            Document.COLUMN_DOCUMENT_ID,
            Document.COLUMN_DISPLAY_NAME,
            Document.COLUMN_MIME_TYPE,
            Document.COLUMN_SIZE,
            Document.COLUMN_LAST_MODIFIED,
            Document.COLUMN_FLAGS,
        )
    }
}
