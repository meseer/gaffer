package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/meseer/gaffer/internal/cli"
	"github.com/meseer/gaffer/internal/term"
)

// version is overridden at build time via -ldflags "-X main.version=v0.x.y".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app := cli.NewApp(version)
	if err := app.Run(ctx, os.Args[1:]); err != nil {
		st := term.ForWriter(os.Stderr)
		fmt.Fprintf(os.Stderr, "%s %v\n", st.BoldRed("gaffer:"), err)
		os.Exit(1)
	}
}
