package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"csgclaw/cli"
)

func main() {
	log.SetFlags(0)
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		log.Fatal(err)
	}
}

func run(args []string) error {
	app := cli.New()
	return executeWithSignalContext(args, app.Execute)
}

func executeWithSignalContext(args []string, execFn func(context.Context, []string) error) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	go func() {
		for {
			select {
			case sig := <-signals:
				if len(args) > 0 && args[0] == "_desktop-serve" && sig == syscall.SIGTERM {
					// Desktop owns this process through its control pipe. A port-based
					// kill can also select the browser proxy's outbound connections.
					slog.Warn("ignoring SIGTERM for supervised desktop backend; use the desktop shutdown control")
					continue
				}
				// Restore default signal handling before starting cleanup so a
				// second Ctrl+C can terminate a blocked shutdown.
				signal.Stop(signals)
				cancel()
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	return execFn(ctx, args)
}
