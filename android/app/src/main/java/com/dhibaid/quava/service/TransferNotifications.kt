package com.dhibaid.quava.service

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.os.Build
import android.text.format.Formatter
import androidx.core.app.NotificationCompat
import com.dhibaid.quava.MainActivity
import com.dhibaid.quava.R
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch

/**
 * One notification per transfer, following [FileTransfers.transfers]: a
 * progress bar with Pause/Resume and Cancel while it moves, then how it
 * ended. Tapping a moving or failed one opens the Files screen; tapping a
 * received file opens the file.
 */
internal class TransferNotifications(private val context: Context) {
    private val manager = context.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager

    private class Shown(val key: String, val at: Long)

    private val shown = mutableMapOf<Long, Shown>()

    init {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            // Progress updates arrive every second; they must never make a sound.
            manager.createNotificationChannel(
                NotificationChannel(PROGRESS_CHANNEL, "File transfers in progress", NotificationManager.IMPORTANCE_LOW)
            )
            manager.createNotificationChannel(
                NotificationChannel(DONE_CHANNEL, "Finished file transfers", NotificationManager.IMPORTANCE_DEFAULT)
            )
        }
        // Left over from a service that was killed: their transfers are gone.
        clearInFlight()
    }

    /**
     * Removes progress notifications. Their Pause and Cancel buttons name a
     * transfer by an ID that the next service hands out again.
     */
    fun clearInFlight() {
        runCatching {
            for (active in manager.activeNotifications) {
                if (active.tag == TAG && active.notification.flags and Notification.FLAG_ONGOING_EVENT != 0) {
                    manager.cancel(TAG, active.id)
                }
            }
        }
        shown.clear()
    }

    fun follow(scope: CoroutineScope, transfers: StateFlow<List<FileTransfer>>) {
        scope.launch { transfers.collect(::sync) }
    }

    private fun sync(list: List<FileTransfer>) {
        val now = System.currentTimeMillis()
        for (transfer in list) {
            // A queued file is not moving yet; its notification starts with it.
            if (transfer.status == TransferStatus.QUEUED) continue
            val key = "${transfer.status}/${transfer.paused}/${transfer.pausedByPeer}"
            val previous = shown[transfer.id]
            if (previous != null && previous.key == key) {
                // Ended ones are shown once; moving ones are limited to the
                // rate Android itself enforces before dropping updates.
                if (!transfer.moving || now - previous.at < UPDATE_INTERVAL_MS) continue
            }
            shown[transfer.id] = Shown(key, now)
            post(transfer)
        }
    }

    private fun post(transfer: FileTransfer) {
        val tag = TAG
        val id = transfer.id.toInt()

        // Cancelled right here: the person who did it needs no notification.
        if (transfer.status == TransferStatus.CANCELLED && transfer.error == null) {
            manager.cancel(tag, id)
            return
        }

        val sending = transfer.direction == TransferDirection.SEND
        val builder = when (transfer.status) {
            TransferStatus.ACTIVE, TransferStatus.QUEUED -> moving(transfer, sending)
            TransferStatus.DONE -> NotificationCompat.Builder(context, DONE_CHANNEL)
                .setContentTitle(transfer.name)
                .setContentText(if (sending) "Sent to your computer" else "Received from your computer")
                .setContentIntent(if (sending) openFiles(id) else openFile(transfer) ?: openFiles(id))
                .setAutoCancel(true)

            TransferStatus.CANCELLED, TransferStatus.FAILED -> NotificationCompat.Builder(context, DONE_CHANNEL)
                .setContentTitle(
                    if (transfer.status == TransferStatus.CANCELLED) "Cancelled ${transfer.name}"
                    else "Couldn't ${if (sending) "send" else "receive"} ${transfer.name}"
                )
                .setContentText(transfer.error)
                .setContentIntent(openFiles(id))
                .setAutoCancel(true)
        }
        manager.notify(tag, id, builder.setSmallIcon(R.drawable.ic_stat_quava).build())
    }

    private fun moving(transfer: FileTransfer, sending: Boolean): NotificationCompat.Builder {
        val sizes = "${size(transfer.bytesDone)} of ${size(transfer.size)}"
        val text = when {
            transfer.pausedByPeer -> "Paused on your computer · $sizes"
            transfer.paused -> "Paused · $sizes"
            transfer.bytesPerSecond > 0 -> "$sizes · ${size(transfer.bytesPerSecond)}/s"
            else -> sizes
        }
        val percent = (transfer.progress * 100).toInt()
        val id = transfer.id.toInt()
        return NotificationCompat.Builder(context, PROGRESS_CHANNEL)
            .setContentTitle("${if (sending) "Sending" else "Receiving"} ${transfer.name}")
            .setContentText(text)
            .setProgress(100, percent, transfer.size <= 0)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setSilent(true)
            .setCategory(NotificationCompat.CATEGORY_PROGRESS)
            .setContentIntent(openFiles(id))
            .addAction(
                0,
                if (transfer.paused) "Resume" else "Pause",
                control(
                    transfer.id,
                    if (transfer.paused) QuavaService.FILE_TRANSFER_RESUME else QuavaService.FILE_TRANSFER_PAUSE
                ),
            )
            .addAction(0, "Cancel", control(transfer.id, QuavaService.FILE_TRANSFER_CANCEL))
    }

    private fun size(bytes: Long) = Formatter.formatShortFileSize(context, bytes)

    private fun control(transferId: Long, action: String): PendingIntent {
        val intent = Intent(context, QuavaService::class.java).apply {
            this.action = QuavaService.ACTION_FILE_TRANSFER
            putExtra(QuavaService.EXTRA_TRANSFER_ID, transferId)
            putExtra(QuavaService.EXTRA_FILE_TRANSFER_ACTION, action)
        }
        // One request code per transfer and action, so their extras never
        // overwrite each other (equal intents differ only by request code).
        val slot = when (action) {
            QuavaService.FILE_TRANSFER_PAUSE -> 0
            QuavaService.FILE_TRANSFER_RESUME -> 1
            else -> 2
        }
        val requestCode = (transferId * 4 + slot).toInt()
        val flags = PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            PendingIntent.getForegroundService(context, requestCode, intent, flags)
        } else {
            PendingIntent.getService(context, requestCode, intent, flags)
        }
    }

    private fun openFiles(requestCode: Int): PendingIntent = PendingIntent.getActivity(
        context,
        requestCode,
        Intent(context, MainActivity::class.java).apply {
            flags = Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP
            putExtra(QuavaService.EXTRA_OPEN_FILES, true)
        },
        PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )

    private fun openFile(transfer: FileTransfer): PendingIntent? {
        val uri = transfer.uri ?: return null
        val view = Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(uri, transfer.mimeType ?: "*/*")
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        if (view.resolveActivity(context.packageManager) == null) return null
        return PendingIntent.getActivity(
            context, transfer.id.toInt(), view,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
    }

    companion object {
        // Tagged, so these IDs can't collide with mirrored host notifications,
        // whose IDs the computer picks.
        private const val TAG = "quava-file"
        private const val PROGRESS_CHANNEL = "quava_file_progress"
        private const val DONE_CHANNEL = "quava_files"
        private const val UPDATE_INTERVAL_MS = 1_000L
    }
}
