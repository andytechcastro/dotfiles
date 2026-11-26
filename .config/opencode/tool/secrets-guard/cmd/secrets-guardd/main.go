// Command secrets-guardd is a resident daemon that redacts secrets from text
// before it reaches external LLM providers, and rehydrates placeholders on
// demand. Transport: HTTP/1.1 over a unix socket. See package server for the
// API contract and README.md for operations.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"secrets-guard/internal/audit"
	"secrets-guard/internal/engine"
	"secrets-guard/internal/platform"
	"secrets-guard/internal/server"
	"secrets-guard/internal/store"
	"secrets-guard/internal/version"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[secrets-guardd] ")

	args := os.Args[1:]
	cmd := "help"
	if len(args) > 0 {
		cmd = args[0]
	}

	var err error
	switch cmd {
	case "serve":
		err = runServe()
	case "health":
		err = runHealth()
	case "version":
		fmt.Println(version.Version)
	case "help", "-h", "--help":
		usage()
		os.Exit(2)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatalf("fatal: %v", err)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage: secrets-guardd <command>

commands:
  serve     start the redaction daemon (unix socket, foreground)
  health    ping the running daemon's /v1/health, print JSON, exit 0/1
  version   print version and exit

environment (shared contract with the client shim — see README):
  SECRETS_GUARD_SOCK    socket path override (disables the fallback)
  SECRETS_GUARD_STATE   state dir for pepper + audit + pid
  SECRETS_GUARD_FILES   colon- or comma-separated seed files
`)
}

// runServe is the composition root: platform inputs flow inward, engine at
// the core, server as the driving adapter. No logic lives here.
func runServe() error {
	home, err := platform.Home()
	if err != nil {
		return err
	}
	paths := platform.DefaultPaths(home)

	pepper, err := platform.LoadPepper(paths.Pepper)
	if err != nil {
		return err
	}

	aw, err := audit.Open(paths.Audit)
	if err != nil {
		return err
	}

	st := store.New(pepper)
	eng := engine.New(st, platform.LoadSeeds(home), nil, aw)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err = server.Run(ctx, server.Config{
		Eng:            eng,
		Store:          st,
		Audit:          aw,
		Version:        version.Version,
		SocketPath:     paths.Socket,
		SocketFallback: paths.Fallback,
		PIDPath:        paths.PID,
	})
	if errors.Is(err, server.ErrAlreadyRunning) {
		fmt.Println("already running")
		return nil
	}
	return err
}

// runHealth probes every bind candidate, because the daemon may have had to
// fall back to the persistent socket (long XDG_RUNTIME_DIR, container with no
// runtime dir). Probing only the primary would report "no such file" for a
// daemon that is in fact serving.
func runHealth() error {
	home, err := platform.Home()
	if err != nil {
		return err
	}
	paths := platform.DefaultPaths(home)
	for _, sock := range []string{paths.Socket, paths.Fallback} {
		if sock == "" {
			continue
		}
		status, body, err := server.Health(context.Background(), sock)
		if err != nil {
			fmt.Fprintf(os.Stderr, "health check failed on %s: %v\n", sock, err)
			continue
		}
		os.Stdout.Write(body)
		if status != 200 {
			os.Exit(1)
		}
		return nil
	}
	fmt.Fprintln(os.Stderr, "health check failed: no daemon reachable on any candidate")
	os.Exit(1)
	return nil
}
