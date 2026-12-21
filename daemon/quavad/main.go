// Command quavad is the Quava daemon. The daemon itself is in quavad/common;
// each OS supplies its platform from its own package, chosen in
// platform_<os>.go.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"libquava/config"
	"libquava/profiling"
	"quavad/common"
)

func main() {
	runCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	store, err := config.Open("")
	if err != nil {
		fatal(err)
	}

	// pprof exposes process memory and goroutines to other local users, so
	// enable its HTTP listener only when explicitly requested for debugging.
	if os.Getenv("QUAVA_ENABLE_PPROF") == "1" {
		defer startProfiling()()
	}

	daemon := common.New(runCtx, store)
	if err := daemon.Run(newPlatform(store, daemon.Hooks())); err != nil {
		fatal(err)
	}
}

// startProfiling starts the profiling server and returns its shutdown function.
// The caller must defer the returned function: deferring inside this function
// would stop the server as soon as it returned.
func startProfiling() func() {
	profiler, err := profiling.Start(
		profiling.Config{
			Address:              "127.0.0.1:6060",
			MutexProfileFraction: 5,
			BlockProfileRate:     1,
		},
		slog.Default(),
	)

	if err != nil {
		slog.Error("profiling initialization failed", "error", err)
		return func() {}
	}

	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := profiler.Stop(ctx); err != nil {
			slog.Error("profiling shutdown failed", "error", err)
		}
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "quavad:", err)
	os.Exit(1)
}
