## Definitions:

1. Client: Android device
2. Host/Daemon: Linux device
3. DE: Desktop Environment

## Broad Feature list:

- [x] Ping
- [x] Ring
- [x] Unpair
- [x] Device status
- [x] Clipboard Sync
- [x] Notification Sync
- [x] Remote Input
- [x] Multimedia Controls
- [x] SSH
- [ ] ~~Pre-saved command running~~
- [x] File Transfer
- [ ] Exit Node/VPN
- [ ] Screenshare/RDP
- [ ] SMS Interaction
- [ ] Password Manager(?)
- [ ] 2FA code sync(?)
- [ ] DE specific tools/extensions(?)

## QOL functionality:

- [x] Auto-connect to paired devices
- [x] Mute host audio when an incoming call is detected
- [ ] Pause host audio when an active call is detected
- [ ] Customization of UI (maybe custom CSS)
- [ ] Allow brightness control of both client and host from the other device

## In depth features:

### Ping

- [x] Send a push notification to client from host
- [ ] Send a push notification to host from client

### Ring

- [x] Play the alarm sound on the client device when invoked from host
- [x] Ring at full volume, then restore the previous volume afterwards
- [x] Stop ringing automatically after 60 seconds

### Unpair

- [x] Unpair the both devices when request comes from either side
- [ ] Delete all data related to the other device when unpairing

### Device status

- [x] Show the battery percentage of the client device on the host
- [ ] Show the battery percentage of the host device on the client
- [x] Show the network status of the client device on the host
- [ ] Show the network status of the host device on the client
- [x] Show the storage status of the client device on the host
- [ ] Show the storage status of the host device on the client
- [x] Show bluetooth status of the client device on the host
- [ ] Show bluetooth status of the host device on the client
- [ ] Allow the user to set a threshold for battery percentage and notify when it goes below that threshold
- [ ] Allow user to modify Wifi/Bluetooth state of the client device from the host
- [ ] Allow user to modify Wifi/Bluetooth state of the host device from the client

### Clipboard Sync

- [ ] Sync the clipboard of the client device with the host device (manual push only)
- [x] Sync the clipboard of the host device with the client device
- [ ] Allow sending data other than text (images, files, etc.) from the host to the client device
- [ ] Allow sending data other than text (images, files, etc.) from the client to the host device

### Notification Sync

- [x] Sync the notifications of the client device with the host device
- [x] Sync the notifications of the host device with the client device
- [x] Allow user to pick notification sync direction (host to client, client to host, both, none)
- [x] Allow user to interact with the notifications (reply, dismiss, etc.) from the host device
- [ ] Allow user to interact with the notifications (reply, dismiss, etc.) from the client device
- [x] Allow user to dismiss host notifications from the client device (clears them on the host too)
- [x] Allow user to block specific notifications from the client device
- [x] Allow user to disable grouping of notifications from the client device
- [x] Allow user to modify slient notifications behaviour for pushing to the device
- [x] Allow user to block specific notification types from the client device
- [x] Allow user to use the app icon instead of notification icon for notifications from the client device

### Remote Input

- [x] Allow user to control the host device from the client device (mouse, keyboard)
- [x] Touchpad gestures on the client: drag to move, tap to click, two fingers to scroll
- [x] Type on the host using the client's keyboard
- [x] Allow user to block remote control requests from the client device
- [x] Allow user to enable remote control automatically on connect

### Multimedia Controls

- [x] Allow user to control the multimedia playback on the host device from the client device
- [ ] Allow user to control the multimedia playback on the client device from the host device
- [x] Show the now-playing track (title, artist, artwork) on the client device
- [x] Allow user to seek, shuffle and loop from the client device
- [x] Allow user to pick which media player on the host to control (or let it pick automatically)
- [x] Allow master volume control of the host device from the client device
- [x] Allow user to mute/unmute the host device's audio from the client device
- [x] Allow user to manage host audio outputs (volume, mute, default device) from the host
- [ ] Allow master volume control of the client device from the host device

### SSH

- [x] Allow user to connect to the host device via SSH from the client device
- [x] Tunnel SSH over the existing encrypted session (no open listening port on the host)
- [x] Use a single-use, per-connection key for each SSH session
- [x] Built-in terminal on the client device (scrollback, Ctrl key, paste, adjustable font size, resizes with the screen)

### File Transfer

- [x] Send files from the host to the client device
- [x] Send files from the client device to the host (via Android's "Share" menu)
- [x] Accept or decline incoming files
- [x] Show transfer progress and speed, with notifications on both devices
- [x] Allow user to pause, resume and cancel transfers from either device
- [x] Never overwrite existing files when saving received files (renamed as "name (1)")
- [x] Allow user to pick where received files are saved, on both devices
- [x] Mount folders shared by the client device on the host (FUSE, shows up in any file manager)
- [x] Allow user to pick which client folders are shared with the host
- [x] Allow user to pick where client folders are mounted on the host
- [x] Allow user to browse the host's files from the client device (list, create folder, rename, delete, download, upload)
- [x] Allow user to block the client device from browsing the host's files (off by default)
- [ ] Resume a failed or interrupted transfer
- [ ] Verify file integrity after transfer (checksum, hash, etc.)

## QOL functionality:

### Auto-connect

- [x] Automatically connect to paired devices when the daemon starts or the device appears on the network
- [x] Allow user to turn auto-connect on/off per device

### Call handling

- [x] Mute host audio when a call starts on the client device, and unmute it when the call ends
- [ ] Pause host media when an active call is detected
