package main

import (
	"libquava/config"
	"quavad/common"
	"quavad/linux"
)

func newPlatform(store *config.Store, hooks common.Hooks) common.Platform {
	return linux.New(store, hooks)
}
