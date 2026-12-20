package com.dhibaid.quava.protocol

import android.content.Context
import android.util.Base64
import android.util.Log
import com.dhibaid.quava.model.MediaControl
import com.dhibaid.quava.model.RemoteInput
import com.dhibaid.quava.service.DeviceStatus
import com.dhibaid.quava.service.NotificationTransport
import com.upokecenter.cbor.CBORObject
import com.upokecenter.cbor.CBORType
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import java.util.concurrent.ConcurrentHashMap
import org.bouncycastle.jce.provider.BouncyCastleProvider
import java.io.DataInputStream
import java.io.DataOutputStream
import java.nio.ByteBuffer
import java.net.Socket
import java.security.KeyFactory
import java.security.KeyPair
import java.security.KeyPairGenerator
import java.security.MessageDigest
import java.security.PrivateKey
import java.security.PublicKey
import java.security.SecureRandom
import java.security.Signature
import java.security.Provider
import java.security.spec.PKCS8EncodedKeySpec
import java.security.spec.X509EncodedKeySpec
import javax.crypto.KeyAgreement
import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec


/** Wire-compatible responder for daemon/libquava's pairing.Initiate. */
class PairingProtocol(private val appContext: Context) {
    private val random = SecureRandom()
    private val provider: Provider = BouncyCastleProvider()
    private val writeLock = Any()
    private val identity: Identity

    init {
        // Android ships an older provider named "BC". Passing our bundled
        // provider directly avoids accidentally selecting that incomplete one.
        identity = IdentityStore(appContext, provider).loadOrCreate()
    }

    /** Stable ID advertised over mDNS so desktop clients never need a display name. */
    fun localDeviceIdHex(): String = deviceId(identity.publicRaw).joinToString("") { "%02x".format(it) }

    /** True when at least one host has been paired with this phone. */
    fun hasTrustedPeer(): Boolean = IdentityStore(appContext, provider).peerIds().isNotEmpty()

    /** Display name of the paired host, as last reported by it. */
    fun trustedHostName(): String? =
        IdentityStore(appContext, provider).let { store -> store.peerIds().firstNotNullOfOrNull { store.nameOf(it) } }

    /** Remembers the name a paired host reports, so it can be shown while offline. */
    internal fun rememberHostName(deviceId: ByteArray, name: String) =
        IdentityStore(appContext, provider).saveName(deviceId, name)

    /** Removes every trust record, so no host can open a session until paired again. */
    fun forgetAllPeers() {
        val store = IdentityStore(appContext, provider)
        store.peerIds().forEach(store::forgetPeer)
    }

    class BusyException : Exception()

    class Session internal constructor(
        internal val socket: Socket,
        internal val input: DataInputStream,
        internal val output: DataOutputStream,
        internal val request: Message,
        internal val initiatorDeviceId: ByteArray,
        internal val initiatorPublicKey: ByteArray,
        internal val initiatorNonce: ByteArray,
        internal val responderNonce: ByteArray,
        internal val responderEphemeral: KeyPair,
        internal val responderDeviceId: ByteArray,
        val peerName: String,
    ) {
        private val userConfirmation = CompletableDeferred<Boolean>()

        fun confirm(accepted: Boolean) {
            userConfirmation.complete(accepted)
        }

        internal fun awaitConfirmation(): Boolean = runBlocking { userConfirmation.await() }

        fun close() = try {
            socket.close()
        } catch (_: Exception) {
        }
    }

    internal fun readInitial(socket: Socket): Message {
        socket.soTimeout = PAIRING_TIMEOUT_MS
        return readMessage(DataInputStream(socket.getInputStream()))
    }

    /** Reads PAIR_REQUEST and sends PAIR_CHALLENGE before asking the user. */
    internal fun begin(socket: Socket, request: Message, onChallenge: (String, Int, Session) -> Unit): Session {
        socket.soTimeout = PAIRING_TIMEOUT_MS
        val input = DataInputStream(socket.getInputStream())
        val output = DataOutputStream(socket.getOutputStream())
        requireMessage(request, PAIR_REQUEST)

        val initiatorDeviceId = request.bytes(0, DEVICE_ID_BYTES)
        val initiatorPublicKey = request.bytes(1, ED25519_PUBLIC_KEY_BYTES)
        val initiatorNonce = request.bytes(2, NONCE_BYTES)
        require(request.uints(3).contains(PROTOCOL_VERSION)) {
            "peer does not support protocol version $PROTOCOL_VERSION; update Quava on both devices"
        }
        require(initiatorDeviceId.contentEquals(deviceId(initiatorPublicKey))) { "initiator device ID does not match public key" }
        val peerName = request.string(4).ifBlank { socket.inetAddress.hostAddress }

        val responderNonce = randomBytes(NONCE_BYTES)
        val responderEphemeral = x25519KeyPair()
        val responderDeviceId = deviceId(identity.publicRaw)
        val session = Session(
            socket, input, output, request, initiatorDeviceId, initiatorPublicKey,
            initiatorNonce, responderNonce, responderEphemeral, responderDeviceId, peerName,
        )
        val code = verificationCode(
            initiatorPublicKey, identity.publicRaw, initiatorNonce, responderNonce, request.transactionId,
        )
        writeMessage(
            output, Message(
                PAIR_CHALLENGE,
                request.transactionId,
                mapOf(
                    0 to responderDeviceId,
                    1 to identity.publicRaw,
                    2 to responderNonce,
                    3 to PROTOCOL_VERSION,
                    4 to rawPublic(responderEphemeral.public),
                    5 to code.toLong(),
                ),
            )
        )
        onChallenge(peerName, code, session)
        return session
    }

    /** Authenticates and completes an approved pairing transaction. */
    fun complete(session: Session) {
        val authenticate = readMessage(session.input)
        requireMatchingMessage(authenticate, PAIR_AUTHENTICATE, session.request.transactionId)
        val initiatorEphemeral = authenticate.bytes(0, X25519_KEY_BYTES)
        val initiatorSignature = authenticate.bytes(1, ED25519_SIGNATURE_BYTES)
        val transcript = transcript(
            session.request.transactionId,
            session.initiatorDeviceId,
            session.responderDeviceId,
            session.initiatorPublicKey,
            identity.publicRaw,
            session.initiatorNonce,
            session.responderNonce,
            initiatorEphemeral,
            rawPublic(session.responderEphemeral.public),
        )
        require(
            verify(
                session.initiatorPublicKey,
                transcript,
                initiatorSignature
            )
        ) { "initiator signature verification failed" }

        val confirm = readMessage(session.input)
        requireMatchingMessage(confirm, PAIR_CONFIRM, session.request.transactionId)
        require(confirm.bool(1)) { "initiator did not confirm pairing" }
        require(session.awaitConfirmation()) { "pairing rejected by user" }

        val sharedSecret = x25519(session.responderEphemeral.private, initiatorEphemeral)
        val masterSecret = hkdfSha256(
            sha256(session.initiatorNonce + session.responderNonce),
            sharedSecret,
            "quava-pairing-v1".encodeToByteArray(),
            32,
        )
        val confirmationMac = hmacSha256(
            masterSecret,
            "quava-pair-complete".encodeToByteArray() + session.request.transactionId,
        )
        writeMessage(
            session.output, Message(
                PAIR_COMPLETE,
                session.request.transactionId,
                mapOf(
                    0 to session.responderDeviceId,
                    1 to confirmationMac,
                    2 to sign(transcript),
                ),
            )
        )
        val peerCredential = hkdfSha256(
            sha256(session.initiatorNonce + session.responderNonce),
            sharedSecret,
            "quava-pairing-v1".encodeToByteArray(),
            32,
        ).let { master ->
            hkdfSha256(
                sha256(session.request.transactionId),
                master,
                "quava-peer-credential-v1".encodeToByteArray(),
                32
            )
        }
        IdentityStore(appContext, provider).persistPeer(
            session.initiatorDeviceId,
            session.initiatorPublicKey,
            peerCredential,
            session.peerName,
        )
    }

    internal data class RuntimeSession(
        internal val socket: Socket,
        internal val input: DataInputStream,
        internal val output: DataOutputStream,
        internal val transactionId: ByteArray,
        internal val peerDeviceId: ByteArray,
        internal val peerName: String,
    ) {
        fun close() = runCatching { socket.close() }
    }

    internal fun beginSession(socket: Socket, hello: Message): RuntimeSession {
        requireMatchingMessage(hello, SESSION_HELLO, hello.transactionId)
        val peerId = hello.bytes(0, DEVICE_ID_BYTES)
        val peerPublic = hello.bytes(1, ED25519_PUBLIC_KEY_BYTES)
        val peerNonce = hello.bytes(2, NONCE_BYTES)
        require(peerId.contentEquals(deviceId(peerPublic))) { "session peer device ID does not match public key" }
        val trusted = IdentityStore(appContext, provider).loadPeer(peerId) ?: error("unknown peer; pairing required")
        require(trusted.publicKey.contentEquals(peerPublic)) { "session peer identity conflict" }
        val localId = deviceId(identity.publicRaw)
        val localNonce = randomBytes(NONCE_BYTES)
        val transcript = sessionTranscript(
            hello.transactionId,
            peerId,
            localId,
            peerPublic,
            identity.publicRaw,
            peerNonce,
            localNonce
        )
        val output = DataOutputStream(socket.getOutputStream())
        val input = DataInputStream(socket.getInputStream())
        writeMessage(
            output, Message(
                SESSION_CHALLENGE, hello.transactionId, mapOf(
                    0 to localId,
                    1 to identity.publicRaw,
                    2 to localNonce,
                    3 to hmacSha256(trusted.credential, "challenge".encodeToByteArray() + transcript)
                )
            )
        )
        val auth = readMessage(input)
        requireMatchingMessage(auth, SESSION_AUTHENTICATE, hello.transactionId)
        val authMac = auth.bytes(0, HMAC_BYTES)
        require(
            authMac.contentEquals(
                hmacSha256(
                    trusted.credential,
                    "authenticate".encodeToByteArray() + transcript
                )
            )
        ) { "session authentication failed" }
        writeMessage(
            output, Message(
                SESSION_READY, hello.transactionId, mapOf(
                    0 to hmacSha256(trusted.credential, "ready".encodeToByteArray() + transcript)
                )
            )
        )
        // The peer is authenticated. Every frame from here on is encrypted in
        // both directions, with a separate key per direction (the same
        // derivation as the daemon's crypto.SessionKeys).
        val salt = sha256(transcript)
        val hostToPeer =
            hkdfSha256(salt, trusted.credential, SESSION_KEY_HOST_TO_PEER.encodeToByteArray(), FrameCipher.KEY_BYTES)
        val peerToHost =
            hkdfSha256(salt, trusted.credential, SESSION_KEY_PEER_TO_HOST.encodeToByteArray(), FrameCipher.KEY_BYTES)
        val sealedInput = DataInputStream(SealedInputStream(socket.getInputStream(), hostToPeer, MAX_FRAME_BYTES))
        val sealedOutput = DataOutputStream(SealingOutputStream(socket.getOutputStream(), peerToHost, MAX_FRAME_BYTES))

        val peerName = socket.inetAddress.hostAddress ?: "Quava peer"
        return RuntimeSession(socket, sealedInput, sealedOutput, hello.transactionId, peerId, peerName)
    }

    /** Reports battery, signal and storage to the host. It needs no reply. */
    internal fun sendDeviceStatus(session: RuntimeSession, status: DeviceStatus) {
        writeMessage(
            session.output,
            Message(
                DEVICE_STATUS, randomBytes(TRANSACTION_ID_BYTES), mapOf(
                    0 to status.batteryPercent,
                    1 to status.batteryState,
                    2 to status.plug,
                    3 to status.batteryTempC,
                    4 to status.network,
                    5 to status.wifiLevel,
                    6 to status.wifiRssi,
                    7 to status.cellGeneration,
                    8 to status.cellLevel,
                    9 to status.bluetooth,
                    10 to status.airplane,
                    11 to status.storageFree,
                    12 to status.storageTotal,
                    13 to status.model,
                    14 to status.androidVersion,
                    15 to status.sharedFolders,
                )
            )
        )
    }

    /** Tells the host to forget this phone. Best effort: the caller forgets locally regardless. */
    internal fun sendUnpair(session: RuntimeSession) {
        writeMessage(session.output, Message(UNPAIR, randomBytes(TRANSACTION_ID_BYTES), emptyMap()))
    }

    internal fun sendNotificationClear(session: RuntimeSession, id: Int) {
        writeMessage(
            session.output,
            Message(
                CLEAR_NOTIFICATION,
                session.transactionId,
                mapOf(1 to id),
            )
        )
    }

    internal fun sendAndroidNotification(
        session: RuntimeSession,
        notification: NotificationTransport.NotificationData
    ) {
        val actions = notification.actions.map { mapOf(1 to it.title, 2 to it.hasRemoteInput) }
        writeMessage(
            session.output,
            Message(
                NOTIFICATION,
                session.transactionId,
                mapOf(
                    1 to notification.key,
                    2 to notification.app,
                    3 to notification.title,
                    4 to notification.body,
                    5 to notification.icon,
                    6 to actions,
                    7 to notification.category,
                    8 to notification.silent
                )
            )
        )
    }

    internal fun sendAndroidNotificationDismiss(session: RuntimeSession, key: String) {
        writeMessage(session.output, Message(DISMISS_ANDROID_NOTIFICATION, session.transactionId, mapOf(1 to key)))
    }

    /** Reports an active-call state change so the host can mute/unmute itself. */
    internal fun sendCallState(session: RuntimeSession, inCall: Boolean) {
        writeMessage(session.output, Message(CALL_STATE, session.transactionId, mapOf(0 to inCall)))
    }

    // Remote input is asynchronous: the Android UI must never wait for the
    // host before it can process the next touch event. A fresh transaction ID
    // keeps its acknowledgement separate from the session handshake and ping
    // requests.
    internal fun sendRemoteInput(session: RuntimeSession, input: RemoteInput) {
        writeMessage(
            session.output,
            Message(INPUT_EVENT, randomBytes(TRANSACTION_ID_BYTES), input.toPayload()),
        )
    }

    // No existing Android call waits for a correlated reply - every other
    // send here is fire-and-forget, with the matching _ACK case in
    // runSession just logging. Opening a tunnel needs a real request/
    // response round trip, so this keeps one CompletableDeferred per
    // in-flight transaction, registered before the write goes out (the same
    // register-before-write ordering the daemon's sendRequest uses) and
    // completed from runSession's SSH_OPEN_ACK case below.
    private val pendingSshOpenAcks = ConcurrentHashMap<String, CompletableDeferred<Message>>()

    private fun transactionKey(transactionId: ByteArray) = Base64.encodeToString(transactionId, Base64.NO_WRAP)

    /**
     * Opens an SSH tunnel over this already-authenticated session and waits
     * for the daemon to grant or deny it. clientPublicKeyBlob is an
     * ephemeral, never-persisted key generated fresh for this one attempt;
     * its only purpose is to let the daemon mint a single-use SSH
     * credential good for exactly this tunnel.
     */
    internal suspend fun openSshTunnel(session: RuntimeSession, clientPublicKeyBlob: ByteArray): Message {
        val transactionId = randomBytes(TRANSACTION_ID_BYTES)
        val key = transactionKey(transactionId)
        val deferred = CompletableDeferred<Message>()
        pendingSshOpenAcks[key] = deferred
        try {
            writeMessage(session.output, Message(SSH_OPEN, transactionId, mapOf(0 to clientPublicKeyBlob)))
            val ack = withTimeout(SSH_OPEN_TIMEOUT_MS) { deferred.await() }
            // The ack is handed off here, but the caller may have been
            // cancelled in the meantime (the terminal screen closed). It
            // will never install or close this tunnel, so release it now:
            // the daemon counts a granted tunnel as open until it is told
            // otherwise and would refuse every later open.
            currentCoroutineContext().ensureActive()
            return ack
        } catch (error: CancellationException) {
            releaseGrantedTunnel(session, transactionId)
            throw error
        } finally {
            pendingSshOpenAcks.remove(key)
        }
    }

    /**
     * Tells the daemon to drop a tunnel the caller will never use. Safe to
     * send unconditionally: a tunnel that was denied, or one the daemon never
     * created, is already gone on its side and the close is ignored there.
     */
    private fun releaseGrantedTunnel(session: RuntimeSession, tunnelId: ByteArray) {
        runCatching { writeMessage(session.output, Message(SSH_CLOSE, tunnelId, mapOf(0 to "terminal closed"))) }
            .onFailure { Log.w("Quava", "could not release abandoned ssh tunnel", it) }
    }

    internal fun sendSshData(session: RuntimeSession, tunnelId: ByteArray, chunk: ByteArray) {
        writeMessage(session.output, Message(SSH_DATA, tunnelId, mapOf(0 to chunk)))
    }

    internal fun sendSshClose(session: RuntimeSession, tunnelId: ByteArray, reason: String) {
        writeMessage(session.output, Message(SSH_CLOSE, tunnelId, mapOf(0 to reason)))
    }

    // ---- File transfer -----------------------------------------------------------
    //
    // Direct push only (docs/protocol.md, "File transfer"). Either side may
    // push; the subsystem is opened once per session with FT_OPEN and stays
    // open across pushes until either side sends FT_CLOSE. Every request here
    // gets an ack, so outbound requests reuse the register-before-write
    // pattern openSshTunnel uses, keyed by ack type as well as transaction ID:
    // FT_FILE_PUSH and every FT_WRITE of one file share a transaction ID.

    /** What the host's requests are handed to. Each answer becomes that request's ack. */
    internal interface FileTransferPeer {
        /** The host wants to open the subsystem. Null grants it; a string denies it with that reason. */
        fun onOpen(): String?

        /** The host announces a file. Null accepts it; a string declines it with that reason. */
        fun onFilePush(transferId: ByteArray, name: String, size: Long, mimeType: String?): String?

        /** One chunk of an accepted file. */
        fun onWrite(transferId: ByteArray, chunk: ByteArray): WriteResult

        /** The host ended the subsystem, abandoning anything in flight. */
        fun onClose(reason: String)

        /** The host paused or resumed the transfer with this ID. No ack. */
        fun onPause(transferId: ByteArray, paused: Boolean)
    }

    internal sealed interface WriteResult {
        data object Written : WriteResult

        /** A chunk for no transfer this phone knows about; only the chunk is refused. */
        data class Stray(val reason: String) : WriteResult

        /** The transfer itself broke: refuse the chunk, then end the subsystem. */
        data class Failed(val reason: String) : WriteResult
    }

    /**
     * Answers the computer's browse requests (FT_FILE_OP, FT_READ) for the
     * folders this phone shares. It must not block: the session reader hands
     * requests over and moves on, and the answer is sent later with
     * [sendBrowseReply].
     */
    internal interface BrowsePeer {
        fun onRequest(session: RuntimeSession, message: Message)
    }

    // The other way: this phone's file explorer browsing the computer. Each
    // request has its own transaction ID and any number may be in flight.
    private val pendingBrowseAcks = ConcurrentHashMap<String, CompletableDeferred<Message>>()

    /** Sends one browse request to the computer and waits for its answer. */
    internal suspend fun browseComputer(session: RuntimeSession, payload: Map<Int, Any?>): Message {
        val transactionId = newTransactionId()
        val key = transactionKey(transactionId)
        val deferred = CompletableDeferred<Message>()
        pendingBrowseAcks[key] = deferred
        try {
            writeMessage(session.output, Message(FT_FILE_OP, transactionId, payload))
            return withTimeout(BROWSE_TIMEOUT_MS) { deferred.await() }
        } finally {
            pendingBrowseAcks.remove(key)
        }
    }

    /** Answers one browse request with its matching ack type and transaction ID. */
    internal fun sendBrowseReply(session: RuntimeSession, request: Message, payload: Map<Int, Any?>) {
        val ackType = if (request.type == FT_READ) FT_READ_ACK else FT_FILE_OP_ACK
        try {
            writeMessage(session.output, Message(ackType, request.transactionId, payload))
        } catch (_: FrameTooLargeException) {
            // Nothing was written; a huge listing still gets an answer, so
            // the computer does not wait out its timeout. Same shape as the
            // browse server's own failures: ok, reason, code.
            val failure = mapOf(0 to false, 1 to "too many entries to send in one reply", 2 to "io")
            writeMessage(session.output, Message(ackType, request.transactionId, failure))
        }
    }

    /** A message that does not fit in one frame; nothing was written. */
    internal class FrameTooLargeException : IllegalArgumentException("response frame is too large")

    /** An FT_*_ACK's outcome: field 0 is the verdict, field 1 the optional reason. */
    internal data class FileTransferAck(val ok: Boolean, val reason: String?)

    private val pendingFileTransferAcks = ConcurrentHashMap<String, CompletableDeferred<Message>>()

    private fun fileTransferKey(ackType: Long, transactionId: ByteArray) =
        "$ackType/${transactionKey(transactionId)}"

    internal fun newTransactionId(): ByteArray = randomBytes(TRANSACTION_ID_BYTES)

    private suspend fun fileTransferRequest(
        session: RuntimeSession,
        type: Long,
        ackType: Long,
        transactionId: ByteArray,
        payload: Map<Int, Any?>,
    ): FileTransferAck {
        val key = fileTransferKey(ackType, transactionId)
        val deferred = CompletableDeferred<Message>()
        pendingFileTransferAcks[key] = deferred
        try {
            writeMessage(session.output, Message(type, transactionId, payload))
            val ack = withTimeout(FT_ACK_TIMEOUT_MS) { deferred.await() }
            return FileTransferAck(ack.payload[0] as? Boolean ?: false, ack.payload[1] as? String)
        } finally {
            pendingFileTransferAcks.remove(key)
        }
    }

    internal suspend fun openFileTransfer(session: RuntimeSession) =
        newTransactionId().let { fileTransferRequest(session, FT_OPEN, FT_OPEN_ACK, it, emptyMap()) }

    internal suspend fun pushFile(
        session: RuntimeSession,
        transferId: ByteArray,
        name: String,
        size: Long,
        mimeType: String?,
        directory: String? = null,
    ): FileTransferAck {
        val payload = buildMap<Int, Any?> {
            put(0, name)
            put(1, size)
            if (!mimeType.isNullOrBlank()) put(2, mimeType)
            // An upload from the explorer: the computer's folder to put it in.
            if (!directory.isNullOrBlank()) put(3, directory)
        }
        return fileTransferRequest(session, FT_FILE_PUSH, FT_FILE_PUSH_ACK, transferId, payload)
    }

    // Every FT_WRITE of one file carries the same transaction ID, so their
    // acks can't be told apart by ID - only by order. The receiver handles
    // chunks in order and acks each one, so a sender may keep several in
    // flight and match the Nth ack to the Nth chunk. One channel per file
    // collects them in arrival order.
    private val fileChunkAcks = ConcurrentHashMap<String, Channel<Message>>()

    /** Sends one file's chunks without waiting for each ack in turn. Close it when done. */
    internal inner class ChunkStream(
        private val session: RuntimeSession,
        private val transferId: ByteArray,
    ) : AutoCloseable {
        private val key = transactionKey(transferId)
        private val acks = Channel<Message>(Channel.UNLIMITED).also { fileChunkAcks[key] = it }

        fun send(chunk: ByteArray) = writeMessage(session.output, Message(FT_WRITE, transferId, mapOf(0 to chunk)))

        /** The ack for the oldest chunk not yet acknowledged. */
        suspend fun nextAck(): FileTransferAck {
            val ack = withTimeout(FT_ACK_TIMEOUT_MS) { acks.receive() }
            return FileTransferAck(ack.payload[0] as? Boolean ?: false, ack.payload[1] as? String)
        }

        override fun close() {
            fileChunkAcks.remove(key)
            acks.close()
        }
    }

    /**
     * Tells the host the subsystem is over, without waiting for its
     * FT_CLOSE_ACK: this is only sent after something already broke, and the
     * host tears its side down whether or not the ack makes it back.
     */
    internal fun sendFileTransferClose(session: RuntimeSession, reason: String) {
        runCatching { writeMessage(session.output, Message(FT_CLOSE, newTransactionId(), mapOf(0 to reason))) }
            .onFailure { Log.w("Quava", "could not send file transfer close", it) }
    }

    /**
     * Pauses or resumes a transfer on the host's side too. Whichever side is
     * sending stops between chunks; it is a notification, with no ack.
     */
    internal fun sendFileTransferPause(session: RuntimeSession, transferId: ByteArray, paused: Boolean) {
        writeMessage(session.output, Message(FT_PAUSE, transferId, mapOf(0 to paused)))
    }

    private fun handleFileTransferRequest(session: RuntimeSession, message: Message, peer: FileTransferPeer) {
        fun ack(type: Long, ok: Boolean, reason: String?) = writeMessage(
            session.output,
            Message(
                type,
                message.transactionId,
                if (ok || reason == null) mapOf(0 to ok) else mapOf(0 to ok, 1 to reason)
            ),
        )

        when (message.type) {
            FT_OPEN -> {
                val denial = peer.onOpen()
                ack(FT_OPEN_ACK, denial == null, denial)
            }

            FT_FILE_PUSH -> {
                val name = message.payload[0] as? String
                val size = message.payload[1] as? Long
                val denial = if (name == null || size == null || size < 0) {
                    "invalid request"
                } else {
                    peer.onFilePush(message.transactionId, name, size, message.payload[2] as? String)
                }
                ack(FT_FILE_PUSH_ACK, denial == null, denial)
            }

            FT_WRITE -> {
                val chunk = message.payload[0] as? ByteArray
                when (val result = if (chunk == null) WriteResult.Stray("invalid request") else peer.onWrite(
                    message.transactionId,
                    chunk
                )) {
                    WriteResult.Written -> ack(FT_WRITE_ACK, true, null)
                    is WriteResult.Stray -> ack(FT_WRITE_ACK, false, result.reason)
                    is WriteResult.Failed -> {
                        ack(FT_WRITE_ACK, false, result.reason)
                        sendFileTransferClose(session, "file-transfer write failed")
                    }
                }
            }

            FT_CLOSE -> {
                peer.onClose(message.payload[0] as? String ?: "")
                writeMessage(session.output, Message(FT_CLOSE_ACK, message.transactionId, emptyMap()))
            }
        }
    }

    internal fun sendMediaControl(session: RuntimeSession, control: MediaControl) {
        writeMessage(
            session.output,
            Message(
                MULTIMEDIA, randomBytes(TRANSACTION_ID_BYTES), mapOf(
                    1 to control.action,
                    2 to control.busName,
                    3 to control.positionMs,
                    4 to control.enabled,
                    5 to control.loopStatus,
                    6 to control.volume,
                )
            ),
        )
    }

    internal suspend fun runSession(
        session: RuntimeSession,
        onReady: (String) -> Unit,
        onPing: () -> Unit,
        onRing: () -> Unit,
        onClipboardSync: suspend (Message) -> Unit,
        onNotificationSync: suspend (Message) -> Unit,
        onNotificationClear: suspend (Message) -> Unit,
        onNotificationAction: suspend (Message) -> Unit,
        onAndroidNotificationDismiss: suspend (Message) -> Unit,
        onMediaState: (Message) -> Unit,
        onMediaAck: (Message) -> Unit,
        onUnpair: () -> Unit,
        onSshData: (Message) -> Unit,
        onSshClosed: (Message) -> Unit,
        fileTransfers: FileTransferPeer,
        browse: BrowsePeer,
    ) {
        while (!session.socket.isClosed) {
            Log.d("Quava", "waiting for session message...")

            val message = readMessage(session.input)

            Log.d(
                "Quava",
                "received session message type=${message.type}, payload=${message.payload}"
            )

            when (message.type) {
                SESSION_READY -> {
                    val hostname = message.string(1)

                    Log.d(
                        "Quava",
                        "linux SESSION_READY: hostname=$hostname"
                    )

                    onReady(hostname)
                }

                PING -> {
                    Log.d("Quava", "received PING")
                    val silent = message.payload[PING_SILENT] as? Boolean ?: false

                    writeMessage(
                        session.output,
                        Message(
                            PONG,
                            message.transactionId,
                            emptyMap(),
                        ),
                    )

                    if (!silent) onPing()
                }

                RING -> {
                    Log.d("Quava", "received RING")
                    writeMessage(
                        session.output,
                        Message(
                            RING_ACK,
                            message.transactionId,
                            emptyMap(),
                        ),
                    )

                    onRing()
                }

                CLIPBOARD -> {
                    Log.d("Quava", "received clipboard sync")

                    onClipboardSync(message)

                    writeMessage(
                        session.output,
                        Message(
                            CLIPBOARD_ACK,
                            message.transactionId,
                            emptyMap(),
                        ),
                    )
                }

                NOTIFICATION -> {
                    Log.d("Quava", "received notification sync")

                    Log.d("Quava", "notification payload: ${message.payload}")

                    onNotificationSync(message)

                    writeMessage(
                        session.output,
                        Message(
                            NOTIFICATION_ACK,
                            message.transactionId,
                            emptyMap(),
                        )
                    )
                }

                CLEAR_NOTIFICATION -> {
                    Log.d("Quava", "received notification clear")

                    onNotificationClear(message)

                    writeMessage(
                        session.output,
                        Message(
                            CLEAR_NOTIFICATION_ACK,
                            message.transactionId,
                            emptyMap(),
                        )
                    )
                }

                // Android sends this request without blocking the session
                // reader. The Linux acknowledgement is therefore consumed
                // here; it is not an unsolicited request.
                CLEAR_NOTIFICATION_ACK -> {
                    Log.d("Quava", "received notification clear ACK")
                }

                // Android notification forwarding is fire-and-forget so the
                // listener never blocks the main notification pipeline.
                NOTIFICATION_ACK -> Log.d("Quava", "received notification sync ACK")

                // Call-state reporting is fire-and-forget too; the else branch
                // below would otherwise crash the session reader on this ack.
                CALL_STATE_ACK -> Log.d("Quava", "received call state ACK")

                INPUT_EVENT_ACK -> {
                    val accepted = message.payload[0] as? Boolean ?: false
                    if (!accepted) Log.w("Quava", "host rejected remote input")
                }


                MULTIMEDIA_ACK -> {
                    onMediaAck(message)
                }

                // The host forgot this phone: acknowledge, drop trust, end the session.
                UNPAIR -> {
                    writeMessage(
                        session.output,
                        Message(UNPAIR_ACK, message.transactionId, mapOf(0 to true))
                    )
                    onUnpair()
                    return
                }

                UNPAIR_ACK -> Log.d("Quava", "host acknowledged unpair")

                MULTIMEDIA_STATE -> {
                    Log.d("Quava", "received multimedia state")
                    onMediaState(message)
                }

                NOTIFICATION_ACTION -> {
                    onNotificationAction(message); writeMessage(
                        session.output,
                        Message(NOTIFICATION_ACTION_ACK, message.transactionId, emptyMap())
                    )
                }

                DISMISS_ANDROID_NOTIFICATION -> {
                    onAndroidNotificationDismiss(message); writeMessage(
                        session.output,
                        Message(DISMISS_ANDROID_NOTIFICATION_ACK, message.transactionId, emptyMap())
                    )
                }

                SSH_OPEN_ACK -> {
                    val key = transactionKey(message.transactionId)
                    val waiting = pendingSshOpenAcks.remove(key)
                    if (waiting == null || !waiting.complete(message)) {
                        Log.w("Quava", "ssh open ack for an unknown or already-resolved transaction")
                    }
                }

                SSH_DATA -> onSshData(message)

                SSH_CLOSE -> onSshClosed(message)

                // Handled inline, on this reader: each answer is one small
                // write, and handling them in order is what keeps a file's
                // chunks in order.
                FT_OPEN, FT_FILE_PUSH, FT_WRITE, FT_CLOSE ->
                    handleFileTransferRequest(session, message, fileTransfers)

                FT_PAUSE -> (message.payload[0] as? Boolean)?.let {
                    fileTransfers.onPause(message.transactionId, it)
                }

                FT_WRITE_ACK -> {
                    val stream = fileChunkAcks[transactionKey(message.transactionId)]
                    if (stream == null || stream.trySend(message).isFailure) {
                        Log.d("Quava", "file chunk ack with nobody waiting")
                    }
                }

                FT_OPEN_ACK, FT_FILE_PUSH_ACK, FT_CLOSE_ACK -> {
                    val waiting = pendingFileTransferAcks.remove(fileTransferKey(message.type, message.transactionId))
                    // An FT_CLOSE_ACK for a close sent without waiting lands here too.
                    if (waiting == null || !waiting.complete(message)) {
                        Log.d("Quava", "file transfer ack ${message.type} with nobody waiting")
                    }
                }

                // The computer browsing the folders this phone shares. Only
                // sent once the phone reports sharing some (device status 15).
                FT_READ, FT_FILE_OP -> browse.onRequest(session, message)

                // The computer answering this phone's explorer.
                FT_FILE_OP_ACK -> {
                    val waiting = pendingBrowseAcks.remove(transactionKey(message.transactionId))
                    if (waiting == null || !waiting.complete(message)) {
                        Log.d("Quava", "browse answer with nobody waiting")
                    }
                }

                else -> {
                    error("unexpected session message ${message.type}")
                }
            }
        }
    }


    private fun sessionTranscript(
        txId: ByteArray,
        initiatorId: ByteArray,
        responderId: ByteArray,
        initiatorPublic: ByteArray,
        responderPublic: ByteArray,
        initiatorNonce: ByteArray,
        responderNonce: ByteArray
    ): ByteArray =
        "quava-session".encodeToByteArray() +
                txId + initiatorId + responderId + initiatorPublic + responderPublic +
                initiatorNonce + responderNonce

    private data class Identity(val privateKey: PrivateKey, val publicRaw: ByteArray)

    private class IdentityStore(private val context: Context, private val provider: Provider) {
        private val prefs = context.getSharedPreferences("quava-pairing", Context.MODE_PRIVATE)

        fun loadOrCreate(): Identity {
            val storedPrivate = prefs.getString("ed25519-private", null)
            val storedPublic = prefs.getString("ed25519-public", null)
            if (storedPrivate != null && storedPublic != null) {
                val privateKey = KeyFactory.getInstance("Ed25519", provider).generatePrivate(
                    PKCS8EncodedKeySpec(Base64.decode(storedPrivate, Base64.NO_WRAP)),
                )
                return Identity(privateKey, Base64.decode(storedPublic, Base64.NO_WRAP))
            }
            val pair = KeyPairGenerator.getInstance("Ed25519", provider).generateKeyPair()
            val publicRaw = pair.public.encoded.takeLast(32).toByteArray()
            check(
                prefs.edit()
                    .putString("ed25519-private", Base64.encodeToString(pair.private.encoded, Base64.NO_WRAP))
                    .putString("ed25519-public", Base64.encodeToString(publicRaw, Base64.NO_WRAP))
                    .commit()
            ) { "could not persist Android identity" }
            return Identity(pair.private, publicRaw)
        }

        data class TrustedPeer(val publicKey: ByteArray, val credential: ByteArray)

        fun persistPeer(deviceId: ByteArray, publicKey: ByteArray, credential: ByteArray, name: String) {
            val id = Base64.encodeToString(deviceId, Base64.NO_WRAP)
            check(
                prefs.edit()
                    .putString("peer-$id", Base64.encodeToString(publicKey, Base64.NO_WRAP))
                    .putString("peer-credential-$id", Base64.encodeToString(credential, Base64.NO_WRAP))
                    .putString("peer-name-$id", name)
                    .commit()
            ) { "could not persist trusted peer" }
        }

        /** Base64 device IDs of every trusted peer. */
        fun peerIds(): List<String> =
            prefs.all.keys
                .filter { it.startsWith("peer-credential-") }
                .map { it.removePrefix("peer-credential-") }

        fun saveName(deviceId: ByteArray, name: String) {
            val id = Base64.encodeToString(deviceId, Base64.NO_WRAP)
            if (prefs.contains("peer-$id")) prefs.edit().putString("peer-name-$id", name).apply()
        }

        fun nameOf(encodedId: String): String? = prefs.getString("peer-name-$encodedId", null)

        fun forgetPeer(encodedId: String) {
            check(
                prefs.edit()
                    .remove("peer-$encodedId")
                    .remove("peer-credential-$encodedId")
                    .remove("peer-name-$encodedId")
                    .commit()
            ) { "could not forget trusted peer" }
        }

        fun loadPeer(deviceId: ByteArray): TrustedPeer? {
            val id = Base64.encodeToString(deviceId, Base64.NO_WRAP)
            val publicKey = prefs.getString("peer-$id", null) ?: return null
            val credential = prefs.getString("peer-credential-$id", null) ?: return null
            return TrustedPeer(Base64.decode(publicKey, Base64.NO_WRAP), Base64.decode(credential, Base64.NO_WRAP))
        }
    }

    internal data class Message(
        val type: Long,
        val transactionId: ByteArray,
        val payload: Map<Int, Any?>,
    )

    private fun readMessage(input: DataInputStream): Message {
        val size = input.readInt()
        require(size in 1..MAX_FRAME_BYTES) { "invalid frame length $size" }
        val frame = ByteArray(size)
        input.readFully(frame)
        val map = CBORObject.DecodeFromBytes(frame)
        require(map.type == CBORType.Map) { "message is not a CBOR map" }
        val version = map[CBORObject.FromObject(0)].AsInt64Value()
        require(version == PROTOCOL_VERSION) { "unsupported protocol version $version" }
        val type = map[CBORObject.FromObject(1)].AsInt64Value()
        val transactionId = map[CBORObject.FromObject(2)].GetByteString()
        require(transactionId.size == TRANSACTION_ID_BYTES) { "invalid transaction ID" }
        val payloadObject = map[CBORObject.FromObject(3)]
        require(payloadObject.type == CBORType.Map) { "message payload is not a CBOR map" }
        val payload = mutableMapOf<Int, Any?>()
        for (key in payloadObject.keys) {
            payload[key.AsInt32Value()] = payloadObject[key].toValue()
        }
        return Message(type, transactionId, payload)
    }

    @Synchronized
    private fun writeMessage(output: DataOutputStream, message: Message) {
        synchronized(writeLock) {
            val payload = CBORObject.NewMap()
            message.payload.forEach { (key, value) ->
                payload[CBORObject.FromObject(key)] = CBORObject.FromObject(value)
            }
            val encoded = CBORObject.NewMap().apply {
                this[CBORObject.FromObject(0)] = CBORObject.FromObject(PROTOCOL_VERSION)
                this[CBORObject.FromObject(1)] = CBORObject.FromObject(message.type)
                this[CBORObject.FromObject(2)] = CBORObject.FromObject(message.transactionId)
                this[CBORObject.FromObject(3)] = payload
            }.EncodeToBytes()
            if (encoded.size > MAX_FRAME_BYTES) throw FrameTooLargeException()
            // One write of the whole frame: the sealing stream re-scans what it
            // has buffered on every write, so writing the length on its own
            // (writeInt is four one-byte writes) costs five passes, not one.
            val frame = ByteBuffer.allocate(4 + encoded.size).putInt(encoded.size).put(encoded).array()
            output.write(frame)
            output.flush()
        }
    }


    private fun CBORObject.toValue(): Any? = when (type) {
        CBORType.ByteString -> GetByteString()
        CBORType.TextString -> AsString()
        CBORType.Boolean -> AsBoolean()

        CBORType.Array -> values.map { it.toValue() }
        // Go's append([]uint64(nil), empty...) produces a nil slice, which
        // fxamacker/cbor correctly encodes as CBOR null. Capabilities are
        // informational, but the null still has to be decoded safely.

        CBORType.Map -> keys.associate { key ->
            key.toValue() to this[key].toValue()
        }

        CBORType.SimpleValue ->
            if (isNull) null else error("unsupported CBOR simple value")

        CBORType.FloatingPoint -> AsDouble()

        else -> AsInt64Value()
    }

    private fun Message.bytes(key: Int, size: Int): ByteArray = (payload[key] as? ByteArray)?.also {
        require(it.size == size) { "field $key must be $size bytes" }
    } ?: error("field $key must be bytes")

    private fun Message.string(key: Int): String = payload[key] as? String ?: error("field $key must be text")

    @Suppress("UNCHECKED_CAST")
    private fun Message.uints(key: Int): List<Long> =
        payload[key] as? List<Long> ?: error("field $key must be an integer array")

    private fun Message.bool(key: Int): Boolean = payload[key] as? Boolean ?: error("field $key must be boolean")

    private fun requireMessage(message: Message, type: Long) =
        require(message.type == type) { "unexpected message type ${message.type}" }

    private fun requireMatchingMessage(message: Message, type: Long, transactionId: ByteArray) {
        requireMessage(message, type)
        require(message.transactionId.contentEquals(transactionId)) { "transaction ID mismatch" }
    }

    private fun verificationCode(
        initiatorPublic: ByteArray,
        responderPublic: ByteArray,
        initiatorNonce: ByteArray,
        responderNonce: ByteArray,
        transactionId: ByteArray
    ): Int {
        val digest =
            sha256(
                "quava-pairing-code".encodeToByteArray() +
                        initiatorPublic + responderPublic + initiatorNonce + responderNonce + transactionId
            )
        val number = ((digest[0].toLong() and 0xff) shl 24) or
                ((digest[1].toLong() and 0xff) shl 16) or
                ((digest[2].toLong() and 0xff) shl 8) or
                (digest[3].toLong() and 0xff)
        return (number % 1_000_000).toInt()
    }

    private fun transcript(
        transactionId: ByteArray,
        initiatorDeviceId: ByteArray,
        responderDeviceId: ByteArray,
        initiatorPublic: ByteArray,
        responderPublic: ByteArray,
        initiatorNonce: ByteArray,
        responderNonce: ByteArray,
        initiatorEphemeral: ByteArray,
        responderEphemeral: ByteArray
    ): ByteArray =
        "quava-pairing".encodeToByteArray() + byteArrayOf(
            (PROTOCOL_VERSION ushr 56).toByte(),
            (PROTOCOL_VERSION ushr 48).toByte(),
            (PROTOCOL_VERSION ushr 40).toByte(),
            (PROTOCOL_VERSION ushr 32).toByte(),
            (PROTOCOL_VERSION ushr 24).toByte(),
            (PROTOCOL_VERSION ushr 16).toByte(),
            (PROTOCOL_VERSION ushr 8).toByte(),
            PROTOCOL_VERSION.toByte()
        ) + transactionId + initiatorDeviceId + responderDeviceId + initiatorPublic + responderPublic +
                initiatorNonce + responderNonce + initiatorEphemeral + responderEphemeral

    private fun sign(transcript: ByteArray): ByteArray = Signature.getInstance("Ed25519", provider).run {
        initSign(identity.privateKey)
        update(sha256(transcript))
        sign()
    }

    private fun verify(publicRaw: ByteArray, transcript: ByteArray, signature: ByteArray): Boolean =
        Signature.getInstance("Ed25519", provider).run {
            initVerify(ed25519Public(publicRaw))
            update(sha256(transcript))
            verify(signature)
        }

    private fun x25519KeyPair(): KeyPair = KeyPairGenerator.getInstance("X25519", provider).generateKeyPair()
    private fun x25519(privateKey: PrivateKey, peerRaw: ByteArray): ByteArray =
        KeyAgreement.getInstance("X25519", provider).run {
            init(privateKey)
            doPhase(x25519Public(peerRaw), true)
            generateSecret()
        }

    private fun ed25519Public(raw: ByteArray): PublicKey =
        KeyFactory.getInstance("Ed25519", provider).generatePublic(X509EncodedKeySpec(ED25519_PREFIX + raw))

    private fun x25519Public(raw: ByteArray): PublicKey =
        KeyFactory.getInstance("X25519", provider).generatePublic(X509EncodedKeySpec(X25519_PREFIX + raw))

    private fun rawPublic(key: PublicKey): ByteArray = key.encoded.takeLast(32).toByteArray()
    private fun deviceId(publicKey: ByteArray): ByteArray = sha256(publicKey).copyOf(DEVICE_ID_BYTES)
    private fun randomBytes(size: Int): ByteArray = ByteArray(size).also(random::nextBytes)
    private fun sha256(input: ByteArray): ByteArray = MessageDigest.getInstance("SHA-256").digest(input)
    private fun hmacSha256(key: ByteArray, input: ByteArray): ByteArray = Mac.getInstance("HmacSHA256").run {
        init(SecretKeySpec(key, "HmacSHA256"))
        doFinal(input)
    }

    private fun hkdfSha256(salt: ByteArray, ikm: ByteArray, info: ByteArray, length: Int): ByteArray {
        val prk = hmacSha256(salt, ikm)
        var previous = ByteArray(0)
        val output = ArrayList<Byte>()
        var counter = 1
        while (output.size < length) {
            previous = hmacSha256(prk, previous + info + byteArrayOf(counter.toByte()))
            output += previous.toList()
            counter++
        }
        return output.take(length).toByteArray()
    }

    companion object {
        // Version 2 encrypts every session frame; version 1 peers are refused at the handshake.
        private const val PROTOCOL_VERSION = 2L
        internal const val PAIR_REQUEST = 0x01L
        private const val PAIR_CHALLENGE = 0x02L
        private const val PAIR_AUTHENTICATE = 0x03L
        private const val PAIR_CONFIRM = 0x04L
        private const val PAIR_COMPLETE = 0x05L
        internal const val SESSION_HELLO = 0x10L
        private const val SESSION_CHALLENGE = 0x11L
        private const val SESSION_AUTHENTICATE = 0x12L
        private const val SESSION_READY = 0x13L
        private const val PING = 0x20L
        private const val PONG = 0x21L
        private const val RING = 0x22L
        private const val RING_ACK = 0x23L
        private const val CLIPBOARD = 0x24L
        private const val CLIPBOARD_ACK = 0x25L
        private const val NOTIFICATION = 0x26L
        private const val NOTIFICATION_ACK = 0x27L
        private const val CLEAR_NOTIFICATION = 0x28L
        private const val CLEAR_NOTIFICATION_ACK = 0x29L
        private const val NOTIFICATION_ACTION = 0x2aL
        private const val NOTIFICATION_ACTION_ACK = 0x2bL
        private const val DISMISS_ANDROID_NOTIFICATION = 0x2cL
        private const val DISMISS_ANDROID_NOTIFICATION_ACK = 0x2dL
        private const val INPUT_EVENT = 0x2eL
        private const val INPUT_EVENT_ACK = 0x2fL
        private const val UNPAIR = 0x33L
        private const val DEVICE_STATUS = 0x35L
        private const val CALL_STATE = 0x36L
        private const val CALL_STATE_ACK = 0x37L
        private const val UNPAIR_ACK = 0x34L
        private const val SSH_OPEN = 0x38L
        private const val SSH_OPEN_ACK = 0x39L
        private const val SSH_DATA = 0x3aL
        private const val SSH_CLOSE = 0x3bL
        private const val SSH_OPEN_TIMEOUT_MS = 10_000L
        private const val FT_OPEN = 0x3cL
        private const val FT_OPEN_ACK = 0x3dL
        internal const val FT_READ = 0x3eL
        private const val FT_READ_ACK = 0x3fL
        private const val FT_WRITE = 0x40L
        private const val FT_WRITE_ACK = 0x41L
        private const val FT_FILE_OP = 0x42L
        private const val FT_FILE_OP_ACK = 0x43L
        private const val FT_FILE_PUSH = 0x44L
        private const val FT_FILE_PUSH_ACK = 0x45L
        private const val FT_CLOSE = 0x46L
        private const val FT_CLOSE_ACK = 0x47L
        private const val FT_PAUSE = 0x48L

        // Long enough for the host to write the previous chunk to a slow disk.
        private const val FT_ACK_TIMEOUT_MS = 30_000L
        private const val BROWSE_TIMEOUT_MS = 20_000L

        /**
         * Chunks a sender keeps unacknowledged: 1 MiB, enough to fill a
         * Wi-Fi link instead of idling for a round trip after every chunk.
         * The daemon queues up to 256 file-transfer messages before giving
         * up on a stalled transfer, so this stays far below that.
         */
        internal const val FILE_CHUNKS_IN_FLIGHT = 32

        /** Bytes per FT_WRITE: the daemon's SSHDataChunkSize, well inside one frame. */
        internal const val FILE_CHUNK_BYTES = 32 * 1024
        private const val MULTIMEDIA = 0x30L
        private const val MULTIMEDIA_ACK = 0x31L
        private const val MULTIMEDIA_STATE = 0x32L
        private const val PING_SILENT = 0
        private const val SESSION_KEY_HOST_TO_PEER = "quava-session-frames-host-to-peer-v1"
        private const val SESSION_KEY_PEER_TO_HOST = "quava-session-frames-peer-to-host-v1"
        private const val MAX_FRAME_BYTES = 64 * 1024
        private const val PAIRING_TIMEOUT_MS = 120_000
        private const val TRANSACTION_ID_BYTES = 16
        private const val DEVICE_ID_BYTES = 16
        private const val NONCE_BYTES = 32
        private const val ED25519_PUBLIC_KEY_BYTES = 32
        private const val ED25519_SIGNATURE_BYTES = 64
        private const val X25519_KEY_BYTES = 32
        private const val HMAC_BYTES = 32
        private val ED25519_PREFIX = byteArrayOf(0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00)
        private val X25519_PREFIX = byteArrayOf(0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x6e, 0x03, 0x21, 0x00)
    }
}
