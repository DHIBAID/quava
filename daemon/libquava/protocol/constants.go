package protocol

import "time"

const DefaultMaxFrameSize = 64 * 1024

// Payload limits. A whole frame is capped at DefaultMaxFrameSize, so large
// payloads leave room for the message wrapped around them.
const (
	MaxClipboardBytes = 48 * 1024
	MaxArtworkBytes   = 48 * 1024

	// SSHDataChunkSize bounds a single SSHData payload. It stays well under
	// DefaultMaxFrameSize once CBOR map/key overhead and the AEAD tag are
	// accounted for.
	SSHDataChunkSize = 32 * 1024

	// FTWriteChunkSize is the size of one FTWrite chunk of a push.
	FTWriteChunkSize = 32 * 1024

	// Default Tieout for FT*Ack packets.
	FTAckTimeout = 3 * time.Second

	// FTRequestTimeout bounds how long a file-transfer request waits for the
	// peer's ack. Longer than FTAckTimeout because the peer may be writing the
	// previous chunk to slow storage first, but it must exist: sendRequest
	// only gives up when its context does, and the daemon's own callers pass
	// contexts that never expire.
	FTRequestTimeout = 30 * time.Second
)

// Timeouts both peers rely on.
const (
	// FTBrowseRequestTimeout bounds one browse request (FTFileOp/FTRead).
	FTBrowseRequestTimeout = 15 * time.Second

	// HeartbeatInterval is how often a silent Ping is sent on an idle
	// session; HeartbeatTimeout is how long its PingAck may take.
	HeartbeatInterval = 20 * time.Second
	HeartbeatTimeout  = 15 * time.Second
)

// Fixed labels mixed into hashes, MACs and key derivations. Both sides must
// use exactly these bytes, so changing one breaks pairing or sessions.
const (
	PairingVersionInfo  = "quava-pairing-v1"
	PairingCodeLabel    = "quava-pairing-code"
	PeerCredentialLabel = "quava-peer-credential-v1"
	PairCompleteLabel   = "quava-pair-complete"
	FrameAssociatedData = "quava-frame-v1"

	// Labels binding each derived session key to a direction, so the two
	// directions never share a key (which would let a frame be reflected
	// back at its sender).
	SessionKeyHostToPeer = "quava-session-frames-host-to-peer-v1"
	SessionKeyPeerToHost = "quava-session-frames-peer-to-host-v1"
)

// SessionReady payload keys.
const (
	SessionReadyMAC      uint64 = 0
	SessionReadyHostname uint64 = 1
)

// Browse operation names, sent as FTFileOp's op field.
const (
	BrowseOpRoots    = "roots"    // the shared folders, as entries
	BrowseOpList     = "list"     // a folder's entries
	BrowseOpStat     = "stat"     // one entry
	BrowseOpOpen     = "open"     // a handle for reading and writing
	BrowseOpCreate   = "create"   // a new empty file, opened "rw"
	BrowseOpWrite    = "write"    // bytes at an offset; result: count written
	BrowseOpClose    = "close"    // releases a handle
	BrowseOpMkdir    = "mkdir"    // a new folder
	BrowseOpDelete   = "delete"   // a file, or an empty folder
	BrowseOpRename   = "rename"   // to a new path, replacing what is there
	BrowseOpTruncate = "truncate" // to a size
	// BrowseOpPull asks the side being browsed to push a file back, through
	// the ordinary push path (progress, pause, cancel, notifications).
	BrowseOpPull = "pull"
)

// Browse failure codes, so the host can answer the kernel with the right
// errno instead of a generic I/O error.
const (
	BrowseErrNotFound    = "notfound"
	BrowseErrExists      = "exists"
	BrowseErrNotDir      = "notdir"
	BrowseErrIsDir       = "isdir"
	BrowseErrNotEmpty    = "notempty"
	BrowseErrDenied      = "denied"
	BrowseErrReadOnly    = "readonly"
	BrowseErrCrossFolder = "crossfolder" // a rename between two shared folders
	BrowseErrUnsupported = "unsupported"
	BrowseErrBusy        = "busy"
	BrowseErrIO          = "io"
)

const (
	ProtocolName        = "quava-pairing"
	SessionProtocolName = "quava-session"
	// Version 3 introduced a new file transfer protocol
	// that is not backwards compatible with version 2.
	ProtocolVersion = 3

	MessageTypePairRequest      = 0x01
	MessageTypePairChallenge    = 0x02
	MessageTypePairAuthenticate = 0x03
	MessageTypePairConfirm      = 0x04
	MessageTypePairComplete     = 0x05
	MessageTypePairReject       = 0x06
	MessageTypePairCancel       = 0x07

	MessageTypeSessionHello        = 0x10
	MessageTypeSessionChallenge    = 0x11
	MessageTypeSessionAuthenticate = 0x12
	MessageTypeSessionReady        = 0x13

	MessageTypePing    = 0x20
	MessageTypePingAck = 0x21

	MessageTypeRing    = 0x22
	MessageTypeRingAck = 0x23

	MessageTypeSyncClipboard    = 0x24
	MessageTypeSyncClipboardAck = 0x25

	MessageTypeSyncNotification     = 0x26
	MessageTypeSyncNotificationAck  = 0x27
	MessageTypeClearNotification    = 0x28
	MessageTypeClearNotificationAck = 0x29

	// Android-originated notification controls. These use Android's stable
	// StatusBarNotification key rather than the D-Bus numeric ID.
	MessageTypeNotificationAction            = 0x2a
	MessageTypeNotificationActionAck         = 0x2b
	MessageTypeDismissAndroidNotification    = 0x2c
	MessageTypeDismissAndroidNotificationAck = 0x2d
	// Someone needs to find a better name for these constants.

	// InputEvent is sent asynchronously by Android after a session is ready.
	// InputEventAck mirrors its transaction ID after the host has accepted it.
	MessageTypeInputEvent    = 0x2e
	MessageTypeInputEventAck = 0x2f

	// Funny comment on top because everything else has one.
	MessageTypeMultimedia      = 0x30
	MessageTypeMultimediaAck   = 0x31
	MessageTypeMultimediaState = 0x32
	// The above is the only one without an Ack pair, wow.

	// Either side may send Unpair on an authenticated session to say "forget
	// me". The receiver removes the sender's trust record and acknowledges.
	MessageTypeUnpair    = 0x33
	MessageTypeUnpairAck = 0x34

	// DeviceStatus is sent by the phone whenever its battery, radios or
	// storage change. It needs no acknowledgement.
	MessageTypeDeviceStatus = 0x35

	// CallState is sent by the phone whenever an active cellular call starts
	// or ends, so the host can mute/unmute its own audio. Acknowledged so the
	// phone knows the mute actually took effect.
	MessageTypeCallState    = 0x36
	MessageTypeCallStateAck = 0x37

	// SSH carries a full interactive shell over the already-authenticated,
	// encrypted session instead of opening its own listening socket. Open
	// carries a connection-scoped ephemeral public key that is the *only*
	// key a freshly built, single-use ssh.ServerConfig will ever accept;
	// Data chunks a continuous PTY byte stream through discrete frames;
	// Close ends the tunnel from either side. There is no SSHDataAck or
	// SSHCloseAck: the underlying pipe's own blocking backpressure is the
	// flow control. All Data/Close frames for one tunnel reuse the Open
	// message's TransactionID, so stray frames from a torn-down tunnel are
	// trivially rejected.
	MessageTypeSSHOpen    = 0x38
	MessageTypeSSHOpenAck = 0x39
	MessageTypeSSHData    = 0x3a
	MessageTypeSSHClose   = 0x3b

	// FTOpen/FTOpenAck establish the file-transfer subsystem once per session
	// (not once per file): FTOpenAck grants or denies with a reason, same shape
	// as every other grant/deny ack here. Once open, only one push runs at a
	// time; FTWrite/FTWriteAck carry its raw chunks, each with the push's
	// transfer ID. FTRead/FTReadAck are not push chunks: they are a browse
	// request (reading from an open handle, with its own transaction ID),
	// like FTFileOp - see docs/protocol.md. FTFilePush/FTFilePushAck is only the
	// unsolicited "incoming file, accept?" handshake - once accepted, the actual
	// bytes travel over the same FTWrite path as any other write, so there is
	// exactly one chunk-transfer implementation, not two.
	//
	// Every Ack above can itself carry a failure reason (permissions, malformed
	// path, I/O error) - there is no separate generic reject message. A missing
	// or errored ack, or a transport error, ends the file-transfer session: see
	// FTClose below.
	MessageFTOpen     = 0x3c
	MessageFTOpenAck  = 0x3d
	MessageFTRead     = 0x3e
	MessageFTReadAck  = 0x3f
	MessageFTWrite    = 0x40
	MessageFTWriteAck = 0x41

	// Browsing. The host reads and changes folders the phone shares (it
	// mounts them as a folder of its own), so the host is always the client
	// here and the phone always answers. Unlike push transfers above, this
	// lane is stateless and concurrent: it needs no FTOpen, many requests may
	// be in flight at once, and a failed ack (a missing file, say - routine
	// for a file manager) fails only that request, never the session. Each
	// request has its own transaction ID. FTFileOp carries every operation
	// but reading, keyed by BrowseKey* below; FTRead carries reads, so the
	// bulk of the traffic has its own type. Paths are "/<root>/<sub path>",
	// with roots as the phone names them.
	MessageFTFileOp    = 0x42
	MessageFTFileOpAck = 0x43

	MessageFTFilePush    = 0x44
	MessageFTFilePushAck = 0x45

	// FTClose ends the file-transfer session (not one transfer - the whole
	// FTOpen). FTCloseAck confirms the peer released its file handle, so the
	// closing side knows it's safe to open a new session rather than racing a
	// still-cleaning-up peer. This differs from SSHClose, which has no ack,
	// because SSH tunnels are independent per-tunnel and don't share this
	// one-operation-at-a-time constraint.
	MessageFTClose    = 0x46
	MessageFTCloseAck = 0x47

	// FTPause pauses (payload 0 = true) or resumes (false) the transfer
	// whose transaction ID it carries. Either side may send it; the sending
	// side of the transfer stops sending new FTWrite chunks while paused, and
	// the chunks already in flight are still written and acked. It is a
	// notification with no ack, like SSHData. Because it shares the transfer's
	// transaction ID with the FTWriteAck a sender may be waiting for, it must
	// be dispatched by type before any response correlation.
	MessageFTPause = 0x48

	// TODO: no retry/resume on a failed or interrupted transfer yet. A missing
	// ack within the deadline, an ack carrying failure, or any transport error
	// ends the whole file-transfer session (FTClose/FTCloseAck); the caller
	// reopens (FTOpen) from scratch to retry.

	// FTFileOp / FTRead request payload keys.
	BrowseKeyOp     uint64 = 0 // FTFileOp only: one of the BrowseOp* names
	BrowseKeyPath   uint64 = 1
	BrowseKeyHandle uint64 = 2 // from an open or create
	BrowseKeyOffset uint64 = 3
	BrowseKeyLength uint64 = 4 // FTRead: bytes wanted, at most BrowseChunkSize
	BrowseKeyData   uint64 = 5 // write
	BrowseKeyTarget uint64 = 6 // rename: the new path
	BrowseKeyMode   uint64 = 7 // open: "r", "rw" or "rwt" (truncate)
	BrowseKeySize   uint64 = 8 // truncate

	// FTFileOpAck / FTReadAck payload keys. Result is an entry, a list of
	// entries, a handle or a count, by operation; Data is read bytes.
	BrowseAckOK     uint64 = 0
	BrowseAckReason uint64 = 1
	BrowseAckCode   uint64 = 2 // one of the BrowseErr* codes on failure
	BrowseAckResult uint64 = 3
	BrowseAckData   uint64 = 4

	// An entry: one file or folder.
	BrowseEntryName     uint64 = 0
	BrowseEntryDir      uint64 = 1
	BrowseEntrySize     uint64 = 2
	BrowseEntryModified uint64 = 3 // unix milliseconds
	BrowseEntryWritable uint64 = 4
	BrowseEntryMode     uint64 = 5 // Unix permission bits, for showing (rwxr-xr-x)

	// BrowseKeyRecursive asks delete to remove a folder with everything in it.
	BrowseKeyRecursive uint64 = 9

	// FTFilePushDirectory is FTFilePush's optional destination folder, for a
	// file uploaded from the phone's explorer into the folder it shows. It
	// is honoured only for a phone allowed to browse this computer; any other
	// push still lands in the file-transfer folder.
	FTFilePushDirectory uint64 = 3

	// BrowseChunkSize bounds one read or write, like SSHDataChunkSize.
	BrowseChunkSize = 32 * 1024

	// MultimediaStateUpdateType identifies whether a multimedia-state payload
	// contains the complete state or only the current playback position.
	MultimediaStateUpdateType uint64 = 20
	MultimediaStateFull       uint64 = 0
	MultimediaStatePosition   uint64 = 1
	// MultimediaStateIcon carries one player's 64x64 PNG icon:
	// key 2 = bus name, key 4 = PNG bytes. Sent separately from full state so
	// it can never push a frame past the size limit.
	MultimediaStateIcon uint64 = 2

	// PingPayloadSilent marks a heartbeat Ping that should not generate a
	// user-visible notification on the receiving device.
	PingPayloadSilent = 0

	ReasonUserRejected         = 0x01
	ReasonAuthenticationFailed = 0x02
	ReasonUnsupportedVersion   = 0x03
	ReasonInvalidMessage       = 0x04
	ReasonTimeout              = 0x05
	ReasonCancelled            = 0x06
	ReasonIdentityConflict     = 0x07
	ReasonInternalError        = 0x08
)
