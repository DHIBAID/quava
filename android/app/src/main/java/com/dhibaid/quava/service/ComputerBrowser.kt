package com.dhibaid.quava.service

import com.dhibaid.quava.protocol.PairingProtocol
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.TimeoutCancellationException
import kotlinx.coroutines.withContext
import java.io.IOException

/** One file or folder on the computer. */
data class ComputerEntry(
    val name: String,
    val dir: Boolean,
    val size: Long,
    /** Unix milliseconds; 0 when unknown. */
    val modified: Long,
    val writable: Boolean,
    /** Unix permission bits. */
    val mode: Int,
) {
    /** "drwxr-xr-x", as a file manager on the computer would show it. */
    val modeText: String
        get() = buildString {
            append(if (dir) 'd' else '-')
            for (shift in intArrayOf(6, 3, 0)) {
                val bits = mode shr shift
                append(if (bits and 4 != 0) 'r' else '-')
                append(if (bits and 2 != 0) 'w' else '-')
                append(if (bits and 1 != 0) 'x' else '-')
            }
        }
}

/** A refused request, with the computer's reason. [code] is one of the browse codes ("denied", "notfound", ...). */
class BrowseException(val code: String, message: String) : Exception(message)

/**
 * This phone's file explorer browsing the paired computer (the computer
 * answers only if it was allowed to in its settings). Paths are absolute
 * paths on the computer. Files come back to the phone as ordinary pushes
 * ([pull]), and go to it with [FileTransfers.send]'s directory, so both
 * show in Files with progress, pause and cancel.
 */
class ComputerBrowser internal constructor(
    private val protocol: PairingProtocol,
    private val session: () -> PairingProtocol.RuntimeSession?,
) {
    /** Where browsing starts: the home folder, then "/". */
    suspend fun roots(): List<ComputerEntry> = entries(request(mapOf(KEY_OP to "roots")))

    suspend fun list(path: String): List<ComputerEntry> = entries(request(mapOf(KEY_OP to "list", KEY_PATH to path)))

    suspend fun mkdir(path: String) {
        request(mapOf(KEY_OP to "mkdir", KEY_PATH to path))
    }

    /** Deletes a file, or a folder with everything in it. */
    suspend fun delete(path: String, folder: Boolean) {
        request(mapOf(KEY_OP to "delete", KEY_PATH to path, KEY_RECURSIVE to folder))
    }

    suspend fun rename(path: String, target: String) {
        request(mapOf(KEY_OP to "rename", KEY_PATH to path, KEY_TARGET to target))
    }

    /** Asks the computer to send a file here; it arrives as a normal transfer. */
    suspend fun pull(path: String) {
        request(mapOf(KEY_OP to "pull", KEY_PATH to path))
    }

    private suspend fun request(payload: Map<Int, Any?>): PairingProtocol.Message = withContext(Dispatchers.IO) {
        val session = session() ?: throw BrowseException("offline", "Not connected to your computer")
        val ack = try {
            protocol.browseComputer(session, payload)
        } catch (_: TimeoutCancellationException) {
            throw BrowseException("timeout", "Your computer didn't answer")
        } catch (_: IOException) {
            throw BrowseException("offline", "Lost connection to your computer")
        }
        if (ack.payload[ACK_OK] as? Boolean != true) {
            val code = ack.payload[ACK_CODE] as? String ?: "io"
            val reason = (ack.payload[ACK_REASON] as? String)?.takeIf { it.isNotBlank() } ?: code
            throw BrowseException(code, reason.replaceFirstChar { it.uppercase() })
        }
        ack
    }

    private fun entries(ack: PairingProtocol.Message): List<ComputerEntry> =
        (ack.payload[ACK_RESULT] as? List<*>).orEmpty().mapNotNull { item ->
            val fields = (item as? Map<*, *>)?.entries?.associate { (it.key as? Number)?.toInt() to it.value }
                ?: return@mapNotNull null
            ComputerEntry(
                name = fields[ENTRY_NAME] as? String ?: return@mapNotNull null,
                dir = fields[ENTRY_DIR] as? Boolean ?: false,
                size = (fields[ENTRY_SIZE] as? Number)?.toLong() ?: 0L,
                modified = (fields[ENTRY_MODIFIED] as? Number)?.toLong() ?: 0L,
                writable = fields[ENTRY_WRITABLE] as? Boolean ?: false,
                mode = (fields[ENTRY_MODE] as? Number)?.toInt() ?: 0,
            )
        }

    private companion object {
        // protocol.BrowseKey*, BrowseAck* and BrowseEntry* on the daemon.
        const val KEY_OP = 0
        const val KEY_PATH = 1
        const val KEY_TARGET = 6
        const val KEY_RECURSIVE = 9
        const val ACK_OK = 0
        const val ACK_REASON = 1
        const val ACK_CODE = 2
        const val ACK_RESULT = 3
        const val ENTRY_NAME = 0
        const val ENTRY_DIR = 1
        const val ENTRY_SIZE = 2
        const val ENTRY_MODIFIED = 3
        const val ENTRY_WRITABLE = 4
        const val ENTRY_MODE = 5
    }
}
