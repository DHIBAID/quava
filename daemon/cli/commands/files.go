package commands

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"quava-cli/models"
	"quava-cli/utils"
)

// Files is `quava files`: push a file to a phone, or choose whether files the
// phone pushes are accepted.
var Files = func() *cobra.Command {
	files := &cobra.Command{
		Use:   "files",
		Short: "Send files to a device, or accept the files it sends.",
	}

	files.AddCommand(
		&cobra.Command{
			Use:   "push <file> <peer-device-id>",
			Short: "Send a file to a connected device.",
			Long: `Send a file to a connected device. It is saved to Download/Quava on the phone.
This returns once the transfer has started; the phone shows its progress.`,
			Args: cobra.ExactArgs(2),
			RunE: func(_ *cobra.Command, args []string) error {
				// The daemon runs elsewhere, so it needs a path that doesn't
				// depend on this shell's working directory.
				path, err := filepath.Abs(args[0])
				if err != nil {
					return err
				}
				if _, err := utils.Call(models.Request{Command: "file-push", PeerDeviceID: args[1], Path: path}); err != nil {
					return err
				}
				fmt.Printf("Sending %s to %s\n", filepath.Base(path), args[1])
				return nil
			},
		},
		&cobra.Command{
			Use:   "dir [path|default]",
			Short: "Show or change where received files are saved.",
			Long: `With no argument, print the folder received files are saved to.
With a path, save them there from now on (it is created if needed).
"default" goes back to ~/quava.`,
			Args: cobra.MaximumNArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				request := models.Request{Command: "file-transfer-dir"}
				if len(args) == 1 {
					request.Command = "file-transfer-dir-set"
					if args[0] != "default" {
						path, err := filepath.Abs(args[0])
						if err != nil {
							return err
						}
						request.Path = path
					}
				}
				reply, err := utils.Call(request)
				if err != nil {
					return err
				}
				fmt.Println(reply.Directory)
				return nil
			},
		},
		&cobra.Command{
			Use:   "mount-dir [path|default]",
			Short: "Show or change where phones' shared folders are mounted.",
			Long: `With no argument, print the folder phones are mounted in (one folder per phone).
With a path, mount them there from now on; phones mounted now move there.
"default" goes back to ~/Phones. The folder must be yours: for a system place
like /mnt, first run: sudo mkdir -p /mnt/phones && sudo chown "$USER" /mnt/phones
File managers list mounts in their sidebar only under your home folder.`,
			Args: cobra.MaximumNArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				request := models.Request{Command: "file-transfer-mount-dir"}
				if len(args) == 1 {
					request.Command = "file-transfer-mount-dir-set"
					if args[0] != "default" {
						path, err := filepath.Abs(args[0])
						if err != nil {
							return err
						}
						request.Path = path
					}
				}
				reply, err := utils.Call(request)
				if err != nil {
					return err
				}
				fmt.Println(reply.Directory)
				return nil
			},
		},
		peerCommand("auto-accept-on", "Accept files this device sends.",
			"Save files the device pushes to the file-transfer folder (~/quava by default) without asking.",
			peerAction{"ft-auto-accept-on", "Files from %s will be accepted"}),
		peerCommand("auto-accept-off", "Decline files this device sends (the default).", "",
			peerAction{"ft-auto-accept-off", "Files from %s will be declined"}),
		peerCommand("browse-on", "Let this device's file explorer browse this computer.",
			`Let the phone's file explorer list, download, upload, rename and delete
files on this computer, with your user's permissions.`,
			peerAction{"browse-enable", "%s can now browse this computer"}),
		peerCommand("browse-off", "Stop this device browsing this computer (the default).", "",
			peerAction{"browse-disable", "%s can no longer browse this computer"}),
	)
	return files
}()
