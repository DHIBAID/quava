package com.dhibaid.quava.service

import android.content.ContentResolver
import android.content.ContentValues
import android.content.Context
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.os.PowerManager
import android.net.wifi.WifiManager
import android.provider.DocumentsContract
import android.provider.MediaStore
import android.provider.OpenableColumns
import android.util.Log
import android.webkit.MimeTypeMap
import androidx.core.content.FileProvider
import com.dhibaid.quava.protocol.PairingProtocol
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.TimeoutCancellationException
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.io.File
import java.io.InputStream
import java.io.OutputStream
import java.util.concurrent.atomic.AtomicLong

enum class TransferDirection { SEND, RECEIVE }

enum class TransferStatus { QUEUED, ACTIVE, DONE, FAILED, CANCELLED }

/** One file on its way to or from the computer, as the Files screen shows it. */
data class FileTransfer(
    val id: Long,
    val name: String,
    val size: Long,
    val direction: TransferDirection,
    val status: TransferStatus,
    val bytesDone: Long = 0,
    /**
     * Why it failed, or who cancelled it. Null for a transfer cancelled on
     * this phone: the person who did it needs no telling.
     */
    val error: String? = null,
    /** Where a received file was saved, for opening it. Null until it is complete. */
    val uri: Uri? = null,
    val mimeType: String? = null,
    val paused: Boolean = false,
    /** Paused on the computer, rather than here. */
    val pausedByPeer: Boolean = false,
    /** Recent speed while moving, 0 while paused, the average once done. */
    val bytesPerSecond: Long = 0,
) {
    val progress: Float
        get() = when {
            status == TransferStatus.DONE -> 1f
            size <= 0 -> 0f
            else -> (bytesDone.toFloat() / size).coerceIn(0f, 1f)
        }

    val moving: Boolean get() = status == TransferStatus.QUEUED || status == TransferStatus.ACTIVE
}

/**
 * Direct file push in both directions over the paired computer's session.
 *
 * Sending: files are queued and pushed one at a time. Receiving: the computer
 * pushes, and every file it sends is accepted and saved to Download/Quava.
 * The computer is already trusted - pairing is the consent - so there is no
 * per-file prompt on this side, the same as clipboard or notification sync.
 *
 * One transfer at a time in either direction, as the daemon enforces too.
 * The one in flight can be paused (either side; the sender waits between
 * chunks) or cancelled (which ends the whole subsystem, as there is no
 * resume).
 */
class FileTransfers internal constructor(
    context: Context,
    private val scope: CoroutineScope,
    private val protocol: PairingProtocol,
    private val session: () -> PairingProtocol.RuntimeSession?,
) {
    private val appContext = context.applicationContext
    private val resolver: ContentResolver = appContext.contentResolver

    private val _transfers = MutableStateFlow<List<FileTransfer>>(emptyList())

    /** Newest first. */
    val transfers: StateFlow<List<FileTransfer>> = _transfers.asStateFlow()

    private val ids = AtomicLong()
    private val queue = Channel<Outgoing>(Channel.UNLIMITED)

    private val lock = Any()
    private var open = false
    private var lastProgressAt = 0L

    /**
     * The transfer in flight, either way. Guarded by [lock]. While there is
     * one, the phone is kept awake and its Wi-Fi out of power saving: a big
     * file takes minutes, and once the screen goes off Android otherwise
     * slows both to a crawl.
     */
    private var current: Run? = null
        set(value) {
            field = value
            locks.hold(value != null)
        }
    private val locks = TransferLocks(appContext)
    private val speeds = mutableMapOf<Long, Speed>() // guarded by lock

    /** Queued files cancelled before their turn. Guarded by [lock]. */
    private val skipped = mutableSetOf<Long>()

    /** Pause and resume notices, written one at a time in the order they were given. */
    private class PauseNotice(
        val session: PairingProtocol.RuntimeSession,
        val transferId: ByteArray,
        val paused: Boolean
    )

    private val pauseNotices = Channel<PauseNotice>(Channel.UNLIMITED)

    private class Outgoing(
        val id: Long,
        val uri: Uri,
        val name: String,
        val size: Long,
        val mimeType: String?,
        /** The computer's folder to put it in (an explorer upload), or null for its file-transfer folder. */
        val directory: String?,
    )

    private class Run(
        val itemId: Long,
        val transferId: ByteArray,
        val direction: TransferDirection,
    ) {
        val paused = MutableStateFlow(false)

        /** Sending: the coroutine pushing the file. */
        var job: Job? = null

        /** Receiving: where the file is being written. */
        var file: IncomingFile? = null

        /**
         * Set before [job] is cancelled on purpose: how the transfer ended,
         * and whether the computer still needs telling (false when it ended
         * the transfer itself, or the connection is gone).
         */
        var ending: Ending? = null
    }

    private class Ending(val status: TransferStatus, val error: String?, val tellComputer: Boolean)

    init {
        scope.launch(Dispatchers.IO) {
            for (next in queue) {
                if (synchronized(lock) { skipped.remove(next.id) }) continue
                // Each file in its own job, so cancelling one leaves the queue running.
                scope.launch(Dispatchers.IO) { push(next) }.join()
            }
        }
        scope.launch(Dispatchers.IO) {
            for (notice in pauseNotices) {
                runCatching { protocol.sendFileTransferPause(notice.session, notice.transferId, notice.paused) }
                    .onFailure { Log.w(TAG, "could not tell the computer about the pause", it) }
            }
        }
    }

    // ---- Controls -----------------------------------------------------------------

    fun pause(id: Long) = setPaused(id, true)

    fun resume(id: Long) = setPaused(id, false)

    private fun setPaused(id: Long, paused: Boolean) {
        // Changed and queued under the lock, so the notices leave in the order given.
        synchronized(lock) {
            val run = current?.takeIf { it.itemId == id } ?: return
            if (run.paused.value == paused) return
            run.paused.value = paused
            session()?.let { pauseNotices.trySend(PauseNotice(it, run.transferId, paused)) }
        }
        edit(id) { it.copy(paused = paused, pausedByPeer = false, bytesPerSecond = speedOnPause(id, paused)) }
    }

    /** Stops a queued or moving transfer. Whatever arrived of a received file is deleted. */
    fun cancel(id: Long) {
        val run = synchronized(lock) {
            current?.takeIf { it.itemId == id } ?: run {
                if (_transfers.value.any { it.id == id && it.status == TransferStatus.QUEUED }) skipped += id
                null
            }
        }
        if (run == null) {
            edit(id) { if (it.status == TransferStatus.QUEUED) it.copy(status = TransferStatus.CANCELLED) else it }
            return
        }
        end(run, Ending(TransferStatus.CANCELLED, null, tellComputer = true))
    }

    /**
     * Ends the run in flight. A send is stopped through its job, whose
     * cleanup does the rest; a receive is torn down here.
     */
    private fun end(run: Run, ending: Ending) {
        val job = synchronized(lock) {
            if (current !== run || run.ending != null) return
            run.ending = ending
            if (run.direction == TransferDirection.RECEIVE) {
                current = null
                open = false
            }
            run.job
        }
        if (run.direction == TransferDirection.SEND) {
            job?.cancel()
            return
        }
        run.file?.abort()
        edit(run.itemId) {
            it.copy(status = ending.status, error = ending.error, paused = false, pausedByPeer = false)
        }
        if (ending.tellComputer) closeOnComputer("cancelled")
    }

    private fun closeOnComputer(reason: String) {
        val session = session() ?: return
        scope.launch(Dispatchers.IO) { protocol.sendFileTransferClose(session, reason) }
    }

    // ---- Sending ------------------------------------------------------------------

    /**
     * Queues files to send to the computer, in order: into [directory] on it
     * when given (an upload from the explorer), else its file-transfer folder.
     */
    fun send(uris: List<Uri>, directory: String? = null) {
        scope.launch(Dispatchers.IO) {
            for (uri in uris) {
                val id = ids.incrementAndGet()
                val source = try {
                    describe(uri)
                } catch (e: Exception) {
                    Log.w(TAG, "cannot read $uri", e)
                    add(
                        FileTransfer(
                            id, uri.lastPathSegment ?: "File", -1, TransferDirection.SEND, TransferStatus.FAILED,
                            error = e.message ?: "Couldn't read this file"
                        )
                    )
                    continue
                }
                add(
                    FileTransfer(
                        id, source.name, source.size, TransferDirection.SEND, TransferStatus.QUEUED,
                        mimeType = source.mimeType
                    )
                )
                queue.send(Outgoing(id, uri, source.name, source.size, source.mimeType, directory))
            }
        }
    }

    private suspend fun push(file: Outgoing) {
        val transferId = protocol.newTransactionId()
        val run = Run(file.id, transferId, TransferDirection.SEND)

        val job = currentCoroutineContext()[Job]
        // One transfer at a time: wait out one the computer is sending.
        while (true) {
            if (session() == null) {
                fail(file.id, "Not connected to your computer")
                return
            }
            val claimed = synchronized(lock) {
                if (skipped.remove(file.id)) return
                (current == null).also { free ->
                    if (free) {
                        current = run
                        run.job = job
                    }
                }
            }
            if (claimed) break
            delay(BUSY_RETRY_MS)
        }
        val session = session() ?: run {
            release(run)
            fail(file.id, "Not connected to your computer")
            return
        }

        // Once the offer may have reached the computer it may hold a receive
        // slot for it, whether or not its answer arrives; only an explicit
        // refusal says it doesn't.
        var offered = false
        try {
            edit(file.id) { it.copy(status = TransferStatus.ACTIVE) }

            if (!synchronized(lock) { open }) {
                val ack = protocol.openFileTransfer(session)
                if (!ack.ok) throw TransferRefused(ack.reason ?: "Your computer turned down file transfer")
                synchronized(lock) { open = true }
            }

            offered = true
            val ack = protocol.pushFile(session, transferId, file.name, file.size, file.mimeType, file.directory)
            if (!ack.ok) {
                offered = false
                throw TransferRefused(ack.reason ?: "Your computer declined the file")
            }

            var sent = 0L
            if (file.size > 0) {
                val input = resolver.openInputStream(file.uri) ?: error("Couldn't open this file")
                input.use { stream ->
                    protocol.ChunkStream(session, transferId).use { chunks ->
                        // Sizes of the chunks sent but not yet acknowledged, oldest first.
                        val inFlight = ArrayDeque<Int>()
                        var acked = 0L

                        suspend fun awaitOldest() {
                            val written = chunks.nextAck()
                            // The computer has already ended its side when it refuses a chunk.
                            if (!written.ok) throw TransferRefused(
                                written.reason ?: "Your computer stopped the transfer"
                            )
                            acked += inFlight.removeFirst()
                            // Progress counts what the computer has confirmed, not what left the phone.
                            progress(file.id, acked)
                        }

                        val buffer = ByteArray(PairingProtocol.FILE_CHUNK_BYTES)
                        while (sent < file.size) {
                            if (run.paused.value) {
                                // Let the computer catch up on what is already in flight,
                                // so the bar shows where the transfer really stopped.
                                while (inFlight.isNotEmpty()) awaitOldest()
                                run.paused.first { !it }
                            }
                            if (inFlight.size >= PairingProtocol.FILE_CHUNKS_IN_FLIGHT) awaitOldest()
                            val want = minOf(buffer.size.toLong(), file.size - sent).toInt()
                            val read = stream.readUpTo(buffer, want)
                            if (read <= 0) break
                            chunks.send(buffer.copyOf(read))
                            inFlight.addLast(read)
                            sent += read
                        }
                        while (inFlight.isNotEmpty()) awaitOldest()
                    }
                }
            }
            // Fewer bytes than announced would leave the computer waiting for the rest forever.
            if (sent != file.size) error("The file changed while it was being sent")

            edit(file.id) {
                it.copy(
                    status = TransferStatus.DONE,
                    bytesDone = file.size,
                    paused = false,
                    bytesPerSecond = averageSpeed(file.id, file.size)
                )
            }
        } catch (e: TimeoutCancellationException) {
            // A timeout is a CancellationException too, but it is a failure, not a cancel.
            Log.w(TAG, "sending ${file.name} timed out", e)
            abandonOnComputer(offered)
            fail(file.id, "Your computer stopped answering")
        } catch (e: CancellationException) {
            val ending = synchronized(lock) { run.ending }
            if (ending == null) throw e // the service is shutting down
            if (offered && ending.tellComputer) abandonOnComputer(true)
            edit(file.id) {
                it.copy(status = ending.status, error = ending.error, paused = false, pausedByPeer = false)
            }
        } catch (e: Exception) {
            Log.w(TAG, "sending ${file.name} failed", e)
            abandonOnComputer(offered && e !is TransferRefused)
            fail(file.id, describeFailure(e))
        } finally {
            release(run)
        }
    }

    private fun release(run: Run) = synchronized(lock) { if (current === run) current = null }

    /**
     * Once offered, the computer may hold a half-written file; ending the
     * subsystem is the only way to make it let go (there is no resume).
     */
    private fun abandonOnComputer(needed: Boolean) {
        if (!needed) return
        synchronized(lock) { open = false }
        session()?.let { protocol.sendFileTransferClose(it, "cancelled") }
    }

    private class TransferRefused(message: String) : Exception(message)

    private fun describeFailure(e: Exception): String =
        e.message?.replaceFirstChar { it.uppercase() } ?: "Something went wrong"

    private class Source(val name: String, val size: Long, val mimeType: String?)

    private fun describe(uri: Uri): Source {
        var name: String? = null
        var size = -1L
        resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE), null, null, null)
            ?.use { cursor ->
                if (cursor.moveToFirst()) {
                    val nameColumn = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                    val sizeColumn = cursor.getColumnIndex(OpenableColumns.SIZE)
                    if (nameColumn >= 0 && !cursor.isNull(nameColumn)) name = cursor.getString(nameColumn)
                    if (sizeColumn >= 0 && !cursor.isNull(sizeColumn)) size = cursor.getLong(sizeColumn)
                }
            }
        // Some providers don't report a size; the file descriptor usually knows.
        if (size < 0) {
            size = runCatching { resolver.openAssetFileDescriptor(uri, "r")?.use { it.length } }.getOrNull() ?: -1L
        }
        require(size >= 0) { "Can't tell how big this file is" }
        return Source(name ?: uri.lastPathSegment ?: "file", size, resolver.getType(uri))
    }

    // ---- Receiving (called on the session reader) -----------------------------------

    /** Hand this to the session reader; it answers the computer's requests. */
    internal val peer = object : PairingProtocol.FileTransferPeer {
        override fun onOpen() = this@FileTransfers.onOpen()
        override fun onFilePush(transferId: ByteArray, name: String, size: Long, mimeType: String?) =
            this@FileTransfers.onFilePush(transferId, name, size, mimeType)

        override fun onWrite(transferId: ByteArray, chunk: ByteArray) = this@FileTransfers.onWrite(transferId, chunk)
        override fun onClose(reason: String) = this@FileTransfers.onClose(reason)
        override fun onPause(transferId: ByteArray, paused: Boolean) = this@FileTransfers.onPause(transferId, paused)
    }

    private fun onOpen(): String? {
        synchronized(lock) { open = true }
        return null
    }

    private fun onFilePush(transferId: ByteArray, name: String, size: Long, mimeType: String?): String? {
        synchronized(lock) {
            if (!open) return "file transfer is not open"
            if (current != null) return "a transfer is already in progress"
        }

        val safeName = safeFileName(name)
        val type = mimeType?.takeIf { it.isNotBlank() } ?: guessMimeType(safeName)
        val file = try {
            IncomingFile.create(appContext, safeName, size, type)
        } catch (e: Exception) {
            Log.w(TAG, "cannot save $safeName", e)
            return "the phone couldn't save the file"
        }

        val id = ids.incrementAndGet()
        add(FileTransfer(id, safeName, size, TransferDirection.RECEIVE, TransferStatus.ACTIVE, mimeType = type))

        // An empty file is complete as soon as it is accepted; no chunk follows.
        if (size == 0L) {
            return if (finishReceiving(id, file)) null else "the phone couldn't save the file"
        }

        val run = Run(id, transferId, TransferDirection.RECEIVE).also { it.file = file }
        val claimed = synchronized(lock) { (current == null).also { if (it) current = run } }
        if (!claimed) {
            // A send claimed the slot while the file was being created.
            file.abort()
            edit(id) { it.copy(status = TransferStatus.FAILED, error = "Busy sending a file") }
            return "a transfer is already in progress"
        }
        return null
    }

    private fun onWrite(transferId: ByteArray, chunk: ByteArray): PairingProtocol.WriteResult {
        val run = synchronized(lock) {
            current?.takeIf { it.direction == TransferDirection.RECEIVE && it.transferId.contentEquals(transferId) }
        } ?: return PairingProtocol.WriteResult.Stray("no active transfer")
        val file = run.file!!

        try {
            file.write(chunk)
        } catch (e: Exception) {
            Log.w(TAG, "writing ${file.displayName} failed", e)
            // The ack carries the failure; the protocol layer then closes the subsystem.
            end(run, Ending(TransferStatus.FAILED, "Couldn't save the file: ${e.message}", tellComputer = false))
            return PairingProtocol.WriteResult.Failed(e.message ?: "write failed")
        }

        if (!file.done) {
            progress(run.itemId, file.written)
            return PairingProtocol.WriteResult.Written
        }

        // Completion and cancellation claim the run the same way: whichever
        // sets its ending first owns it. A finishing run stays current, so
        // nothing else starts until it is saved.
        val completing = synchronized(lock) {
            (current === run && run.ending == null).also {
                if (it) run.ending = Ending(TransferStatus.DONE, null, tellComputer = false)
            }
        }
        if (!completing) return PairingProtocol.WriteResult.Stray("no active transfer")
        val saved = try {
            finishReceiving(run.itemId, file)
        } finally {
            release(run)
        }
        return if (saved) {
            PairingProtocol.WriteResult.Written
        } else {
            synchronized(lock) { open = false }
            PairingProtocol.WriteResult.Failed("the phone couldn't save the file")
        }
    }

    private fun onClose(reason: String) {
        val run = synchronized(lock) {
            open = false
            current
        } ?: return
        // "cancelled" is what the daemon sends when someone cancels there;
        // anything else means its side broke.
        val ending = if (reason == "cancelled" || reason.isBlank()) {
            Ending(TransferStatus.CANCELLED, "Cancelled on your computer", tellComputer = false)
        } else {
            Ending(TransferStatus.FAILED, "Your computer stopped the transfer: $reason", tellComputer = false)
        }
        end(run, ending)
    }

    private fun onPause(transferId: ByteArray, paused: Boolean) {
        val run = synchronized(lock) { current?.takeIf { it.transferId.contentEquals(transferId) } } ?: return
        run.paused.value = paused
        edit(run.itemId) {
            it.copy(
                paused = paused,
                pausedByPeer = paused,
                bytesPerSecond = speedOnPause(run.itemId, paused)
            )
        }
    }

    /** The session is gone: whatever was moving never will. */
    internal fun onSessionEnded() {
        val run = synchronized(lock) {
            open = false
            current
        } ?: return
        end(run, Ending(TransferStatus.FAILED, "Disconnected from your computer", tellComputer = false))
    }

    private fun finishReceiving(id: Long, file: IncomingFile): Boolean = try {
        val saved = file.finish()
        edit(id) {
            it.copy(
                status = TransferStatus.DONE, bytesDone = it.size, uri = saved.uri, name = saved.name,
                paused = false, bytesPerSecond = averageSpeed(id, it.size),
            )
        }
        true
    } catch (e: Exception) {
        Log.w(TAG, "finishing ${file.displayName} failed", e)
        file.abort()
        fail(id, "Couldn't save the file")
        false
    }

    // ---- List ---------------------------------------------------------------------

    /** Drops everything that is no longer moving. */
    fun clearFinished() {
        _transfers.update { list -> list.filter { it.moving } }
    }

    /** Keeps the newest [MAX_LISTED] finished rows; moving ones always stay. */
    private fun add(transfer: FileTransfer) {
        _transfers.update { list ->
            var finished = 0
            (listOf(transfer) + list).filter { it.moving || ++finished <= MAX_LISTED }
        }
    }

    private fun edit(id: Long, change: (FileTransfer) -> FileTransfer) {
        _transfers.update { list -> list.map { if (it.id == id) change(it) else it } }
    }

    private fun fail(id: Long, error: String) =
        edit(id) { it.copy(status = TransferStatus.FAILED, error = error, paused = false, pausedByPeer = false) }

    /** A chunk lands every few milliseconds; the screen only needs a few updates a second. */
    private fun progress(id: Long, bytes: Long) {
        val now = System.currentTimeMillis()
        val rate = synchronized(lock) {
            if (now - lastProgressAt < PROGRESS_INTERVAL_MS) return
            lastProgressAt = now
            speeds.getOrPut(id) { Speed(now) }.update(now, bytes)
        }
        edit(id) { it.copy(bytesDone = bytes, bytesPerSecond = rate) }
    }

    /**
     * Turns progress into a speed: bytes since the last sample, smoothed over
     * a few seconds so the number doesn't jitter, leaving out paused time.
     */
    private class Speed(val startedAt: Long) {
        private var at = startedAt
        private var bytes = 0L
        private var rate = 0.0
        private var pausedAt = 0L
        var pausedFor = 0L
            private set

        fun update(now: Long, done: Long): Long {
            val elapsed = now - at
            if (elapsed >= SPEED_WINDOW_MS) {
                val instant = (done - bytes) * 1000.0 / elapsed
                rate = if (rate == 0.0) instant else 0.6 * rate + 0.4 * instant
                at = now
                bytes = done
            }
            return rate.toLong()
        }

        fun pause(now: Long, paused: Boolean, done: Long) {
            if (paused) {
                if (pausedAt == 0L) pausedAt = now
                rate = 0.0
            } else if (pausedAt != 0L) {
                pausedFor += now - pausedAt
                pausedAt = 0L
                at = now // start measuring again from here
                bytes = done
            }
        }
    }

    private fun speedOnPause(id: Long, paused: Boolean): Long {
        val done = _transfers.value.firstOrNull { it.id == id }?.bytesDone ?: 0L
        synchronized(lock) {
            speeds.getOrPut(id) { Speed(System.currentTimeMillis()) }.pause(System.currentTimeMillis(), paused, done)
        }
        return if (paused) 0L else _transfers.value.firstOrNull { it.id == id }?.bytesPerSecond ?: 0L
    }

    private fun averageSpeed(id: Long, size: Long): Long {
        val speed = synchronized(lock) { speeds.remove(id) } ?: return 0L
        val active = System.currentTimeMillis() - speed.startedAt - speed.pausedFor
        return if (active > 0) size * 1000 / active else 0L
    }

    companion object {
        private const val TAG = "QuavaFiles"
        private const val MAX_LISTED = 50
        private const val PROGRESS_INTERVAL_MS = 150L
        private const val BUSY_RETRY_MS = 500L
        private const val SPEED_WINDOW_MS = 500L

        /** The folder under Downloads that received files go to. */
        const val FOLDER = "Quava"

        /**
         * Only the last path component of what the computer calls the file is
         * used - the same rule the daemon applies to files the phone sends.
         */
        internal fun safeFileName(name: String): String {
            val base = name.substringAfterLast('/').substringAfterLast('\\')
                .filterNot { it.isISOControl() }
                .trim()
            return if (base.isEmpty() || base == "." || base == "..") "file" else base
        }

        private fun guessMimeType(name: String): String =
            MimeTypeMap.getSingleton().getMimeTypeFromExtension(name.substringAfterLast('.', "").lowercase())
                ?: "application/octet-stream"
    }
}

/** Fills [buffer] up to [length] bytes, stopping early only at the end of the stream. */
private fun InputStream.readUpTo(buffer: ByteArray, length: Int): Int {
    var total = 0
    while (total < length) {
        val read = read(buffer, total, length - total)
        if (read < 0) break
        total += read
    }
    return if (total == 0 && length > 0) -1 else total
}

/**
 * Where a file from the computer is written while it arrives.
 *
 * - Download/Quava on Android 10+: a pending MediaStore download, hidden from
 *   other apps until [finish].
 * - Download/Quava before Android 10: a ".part" file in the app's own
 *   storage, renamed when complete.
 * - A folder the user picked: a document created through its provider under
 *   the file's real name. Providers differ in whether they can rename, so
 *   there is no ".part" stage; [abort] deletes it instead, which covers every
 *   broken transfer short of the app being killed mid-file.
 */
private class IncomingFile private constructor(
    private val resolver: ContentResolver,
    private val uri: Uri?,
    private val partFile: File?,
    private val finalFile: File?,
    private val output: OutputStream,
    val displayName: String,
    private val size: Long,
    private val document: Boolean = false,
    private val appContext: Context? = null,
) {
    var written = 0L
        private set

    val done: Boolean get() = written >= size

    class Saved(val name: String, val uri: Uri?)

    fun write(chunk: ByteArray) {
        // The announced size is what the transfer was accepted under.
        require(written + chunk.size <= size) { "more data than announced" }
        output.write(chunk)
        written += chunk.size
    }

    fun finish(): Saved {
        output.close()
        if (document) {
            // The provider may have renamed it on a clash; show the name it kept.
            val name = runCatching {
                resolver.query(uri!!, arrayOf(DocumentsContract.Document.COLUMN_DISPLAY_NAME), null, null, null)
                    ?.use { if (it.moveToFirst()) it.getString(0) else null }
            }.getOrNull()
            return Saved(name ?: displayName, uri)
        }
        if (uri != null && Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            val published =
                resolver.update(uri, ContentValues().apply { put(MediaStore.MediaColumns.IS_PENDING, 0) }, null, null)
            check(published > 0) { "could not publish $displayName" }
            // MediaStore renames on a clash ("photo (1).jpg"); show the name it kept.
            // The file is saved by now: not knowing its name is no reason to fail.
            val download: Uri = uri
            val name = runCatching {
                resolver.query(download, arrayOf(MediaStore.MediaColumns.DISPLAY_NAME), null, null, null)
                    ?.use { if (it.moveToFirst()) it.getString(0) else null }
            }.getOrNull()
            return Saved(name ?: displayName, uri)
        }
        val part: File = partFile!!
        val final: File = finalFile!!
        check(part.renameTo(final)) { "could not rename ${part.name}" }
        // App storage: shared through Quava's FileProvider so a viewer can open it.
        val context: Context? = appContext
        val shared = runCatching { FileProvider.getUriForFile(context!!, context.packageName + FILE_PROVIDER, final) }
            .onFailure { Log.w("QuavaFiles", "no openable link for ${final.name}", it) }
            .getOrNull()
        return Saved(final.name, shared)
    }

    fun abort() {
        runCatching { output.close() }
        uri?.let {
            runCatching {
                if (document) DocumentsContract.deleteDocument(resolver, it) else resolver.delete(it, null, null)
            }
        }
        partFile?.delete()
    }

    companion object {
        fun create(context: Context, name: String, size: Long, mimeType: String): IncomingFile {
            val resolver = context.contentResolver

            ReceiveLocation.writableFolder(context)?.let { tree ->
                val parent =
                    DocumentsContract.buildDocumentUriUsingTree(tree, DocumentsContract.getTreeDocumentId(tree))
                val uri = DocumentsContract.createDocument(resolver, parent, mimeType, name)
                    ?: error("the folder refused a new file")
                val output = try {
                    resolver.openOutputStream(uri) ?: error("no output stream")
                } catch (e: Exception) {
                    runCatching { DocumentsContract.deleteDocument(resolver, uri) }
                    throw e
                }
                return IncomingFile(resolver, uri, null, null, output, name, size, document = true)
            }

            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                val values = ContentValues().apply {
                    put(MediaStore.MediaColumns.DISPLAY_NAME, name)
                    put(MediaStore.MediaColumns.MIME_TYPE, mimeType)
                    put(
                        MediaStore.MediaColumns.RELATIVE_PATH,
                        "${Environment.DIRECTORY_DOWNLOADS}/${FileTransfers.FOLDER}"
                    )
                    put(MediaStore.MediaColumns.IS_PENDING, 1)
                }
                val uri = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
                    ?: error("MediaStore refused the download")
                val output = try {
                    resolver.openOutputStream(uri) ?: error("no output stream")
                } catch (e: Exception) {
                    resolver.delete(uri, null, null)
                    throw e
                }
                return IncomingFile(resolver, uri, null, null, output, name, size)
            }

            // Before Android 10, shared Downloads needs a storage permission;
            // the app's own external files folder does not.
            val dir = File(context.getExternalFilesDir(Environment.DIRECTORY_DOWNLOADS), FileTransfers.FOLDER)
            check(dir.isDirectory || dir.mkdirs()) { "could not create $dir" }
            val stem = name.substringBeforeLast('.', name)
            val ext = name.substring(stem.length)
            var final = File(dir, name)
            var n = 1
            while (final.exists() || File(dir, final.name + ".part").exists()) {
                final = File(dir, "$stem ($n)$ext")
                n++
            }
            val part = File(dir, final.name + ".part")
            return IncomingFile(
                resolver,
                null,
                part,
                final,
                part.outputStream(),
                final.name,
                size,
                appContext = context.applicationContext
            )
        }

        /** Appended to the package name; matches the provider in the manifest. */
        const val FILE_PROVIDER = ".files"
    }
}

/**
 * What keeps a long transfer at full speed with the screen off: a partial
 * wake lock, so the CPU keeps working, and a Wi-Fi lock, so the radio stays
 * out of power saving (high-performance mode where Android still honours it;
 * Android 10+ also gets low-latency mode, which applies while Quava is in
 * front). Held only while a transfer is moving.
 */
private class TransferLocks(context: Context) {
    private val wake = (context.getSystemService(Context.POWER_SERVICE) as PowerManager)
        .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "quava:file-transfer")
        .apply { setReferenceCounted(false) }

    private val wifi = (context.getSystemService(Context.WIFI_SERVICE) as WifiManager).let { manager ->
        @Suppress("DEPRECATION")
        listOfNotNull(
            manager.createWifiLock(WifiManager.WIFI_MODE_FULL_HIGH_PERF, "quava:file-transfer"),
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                manager.createWifiLock(WifiManager.WIFI_MODE_FULL_LOW_LATENCY, "quava:file-transfer-latency")
            } else null,
        ).onEach { it.setReferenceCounted(false) }
    }

    fun hold(on: Boolean) {
        runCatching {
            if (on) {
                // Bounded, so a transfer that never ends can't drain the battery forever.
                wake.acquire(MAX_HOLD_MS)
                wifi.forEach { it.acquire() }
            } else {
                if (wake.isHeld) wake.release()
                wifi.forEach { if (it.isHeld) it.release() }
            }
        }.onFailure { Log.w("QuavaFiles", "could not change transfer locks", it) }
    }

    private companion object {
        const val MAX_HOLD_MS = 6 * 60 * 60 * 1000L
    }
}
