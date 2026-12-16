package main

import (
	"quava-cli/commands"
)

func init() {
	commands.Root.AddCommand(
		commands.Connect,
		commands.Disconnect,
		commands.Unpair,
		commands.AutoConnect,
		commands.Discover,
		commands.Ping,
		commands.Devices,
		commands.Pair,
		commands.Ring,
		commands.Clipboard,
		commands.Notification,
		commands.Input,
		commands.Ssh,
		commands.Files,
		commands.Media,
		commands.Audio,
		commands.Status,
	)
}

func main() {
	commands.Execute()
}
