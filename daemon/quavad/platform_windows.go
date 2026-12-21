package main

import (
	"libquava/config"
	"quavad/common"
	"quavad/windows"
)

func newPlatform(store *config.Store, hooks common.Hooks) common.Platform {
	return windows.New(store, hooks)
}
