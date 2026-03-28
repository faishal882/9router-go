package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/faishal/9router-go/internal/app"
	"github.com/faishal/9router-go/internal/config"
)

func main() {
	cfg, err := config.Load()
	fatalIf(err)
	application := app.New(cfg)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	args := os.Args[1:]
	if len(args) == 0 {
		usage()
		return
	}

	switch args[0] {
	case "serve":
		fatalIf(application.Serve(ctx))
	case "login":
		if len(args) < 2 {
			fatalf("usage: routerd login <codex|gemini|antigravity>")
		}
		fatalIf(application.Login(ctx, args[1]))
		fmt.Println("login successful for", args[1])
	case "claude-install":
		fatalIf(application.ClaudeInstall())
	case "install-systemd":
		binaryPath := ""
		if len(args) >= 2 {
			binaryPath = args[1]
		}
		fatalIf(application.InstallSystemdUserService(binaryPath))
	default:
		usage()
	}
}

func usage() {
	fmt.Println(`9router-go

commands:
  routerd serve
  routerd login codex
  routerd login gemini
  routerd login antigravity
  routerd claude-install
  routerd install-systemd [path-to-routerd]
`)
}

func fatalIf(err error) {
	if err != nil {
		fatalf(err.Error())
	}
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
