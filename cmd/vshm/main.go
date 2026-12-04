// vshm - Very Simple Host Monitor
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/Gevatter-Tod/vshm/internal/cli"
)

func main() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	// Handle interrupt signal
	go func() {
		<-sigChan
		fmt.Println("Received interrupt signal, shutting down...")
		cancel()
	}()

	// Parse command line arguments
	args := os.Args[1:]
	if len(args) == 0 {
		// No arguments: show the usage overview (pure local command — no
		// config, state dir or network needed)
		cli.PrintUsage(os.Stdout)
		return
	}

	// For a known command, `vshm <command> --help` prints command-specific
	// usage and exits 0; an unknown flag prints the overview to stderr and
	// exits nonzero (errors exit nonzero, sanitized).
	if _, known := cli.CommandUsage(args[0]); known {
		if cli.HasHelpFlag(args[1:]) {
			cli.PrintCommandUsage(os.Stdout, args[0])
			return
		}
		// Commands that take their own flags parse them internally.
		if !cli.TakesFlags(args[0]) {
			if f := cli.UnknownFlag(args[1:]); f != "" {
				fmt.Fprintf(os.Stderr, "unknown flag for %s: %s\n", args[0], f)
				cli.PrintUsage(os.Stderr)
				os.Exit(1)
			}
		}
	}

	switch args[0] {
	case "version", "-v", "--version":
		fmt.Println(cli.Version())
	case "help", "--help", "-h":
		if len(args) >= 2 {
			if !cli.PrintCommandUsage(os.Stdout, args[1]) {
				fmt.Fprintf(os.Stderr, "unknown command: %s\n", args[1])
				cli.PrintUsage(os.Stderr)
				os.Exit(1)
			}
			return
		}
		cli.PrintUsage(os.Stdout)
	case "validate-config":
		configPath := ""
		if len(args) >= 2 {
			configPath = args[1]
		}
		if err := cli.ValidateConfig(ctx, configPath); err != nil {
			fmt.Fprintf(os.Stderr, "validate-config: %v\n", err)
			os.Exit(1)
		}
	case "status":
		stateDir := ""
		if len(args) >= 2 {
			stateDir = args[1]
		}
		if err := cli.Status(ctx, stateDir); err != nil {
			fmt.Fprintf(os.Stderr, "status: %v\n", err)
			os.Exit(1)
		}
	case "check":
		checkID, configPath := "", ""
		if len(args) >= 2 {
			checkID = args[1]
		}
		if len(args) >= 3 {
			configPath = args[2]
		}
		if err := cli.RunCheck(ctx, checkID, configPath); err != nil {
			fmt.Fprintf(os.Stderr, "check: %v\n", err)
			os.Exit(1)
		}
	case "once":
		configPath, stateDir := "", ""
		if len(args) >= 2 {
			configPath = args[1]
		}
		if len(args) >= 3 {
			stateDir = args[2]
		}
		// Detect a configured room alias (#...) at startup, resolve it via the
		// homeserver and persist the resolved room ID in the config. Failure is
		// non-fatal: delivery stays fail-closed, monitoring continues.
		if _, err := cli.ResolveConfiguredRoom(ctx, configPath); err != nil {
			fmt.Fprintf(os.Stderr, "vshm: room alias resolution failed, delivery stays blocked: %v\n", err)
		}
		if err := cli.RunOnce(ctx, configPath, stateDir); err != nil {
			fmt.Fprintf(os.Stderr, "once: %v\n", err)
			os.Exit(1)
		}
	case "run":
		configPath, stateDir := "", ""
		if len(args) >= 2 {
			configPath = args[1]
		}
		if len(args) >= 3 {
			stateDir = args[2]
		}
		// Same startup alias resolution as `once`; non-fatal on failure.
		if _, err := cli.ResolveConfiguredRoom(ctx, configPath); err != nil {
			fmt.Fprintf(os.Stderr, "vshm: room alias resolution failed, delivery stays blocked: %v\n", err)
		}
		if err := cli.RunAgent(ctx, configPath, stateDir); err != nil {
			fmt.Fprintf(os.Stderr, "run: %v\n", err)
			os.Exit(1)
		}
	case "validate-matrix":
		cliPath, configPath, roomID := "", "", ""
		if len(args) >= 2 {
			cliPath = args[1]
		}
		if len(args) >= 3 {
			configPath = args[2]
		}
		if len(args) >= 4 {
			roomID = args[3]
		}
		// Resolve a room alias from the config (and persist the resolved room
		// ID) or an alias passed explicitly before validating.
		if _, err := cli.ResolveConfiguredRoom(ctx, configPath); err != nil {
			fmt.Fprintf(os.Stderr, "validate-matrix: %v\n", err)
			os.Exit(1)
		}
		if roomID != "" {
			resolved, err := cli.ResolveRoomArg(ctx, roomID)
			if err != nil {
				fmt.Fprintf(os.Stderr, "validate-matrix: %v\n", err)
				os.Exit(1)
			}
			roomID = resolved
		}
		if err := cli.ValidateMatrix(ctx, cliPath, configPath, roomID); err != nil {
			fmt.Fprintf(os.Stderr, "validate-matrix: %v\n", err)
			os.Exit(1)
		}
	case "test-matrix":
		cliPath, roomID, message := "", "", ""
		if len(args) >= 2 {
			cliPath = args[1]
		}
		if len(args) >= 3 {
			roomID = args[2]
		}
		if len(args) >= 4 {
			message = args[3]
		}
		// An alias configured in the config (used when no room argument is
		// given) is resolved and persisted; an explicit alias argument is
		// resolved for this send only.
		if roomID == "" {
			if _, err := cli.ResolveConfiguredRoom(ctx, ""); err != nil {
				fmt.Fprintf(os.Stderr, "test-matrix: %v\n", err)
				os.Exit(1)
			}
		} else {
			resolved, err := cli.ResolveRoomArg(ctx, roomID)
			if err != nil {
				fmt.Fprintf(os.Stderr, "test-matrix: %v\n", err)
				os.Exit(1)
			}
			roomID = resolved
		}
		if err := cli.TestMatrix(ctx, cliPath, roomID, message); err != nil {
			fmt.Fprintf(os.Stderr, "test-matrix: %v\n", err)
			os.Exit(1)
		}
	case "add-check":
		if err := cli.AddCheck(ctx, args[1:]); err != nil {
			fmt.Fprintf(os.Stderr, "add-check: %v\n", err)
			os.Exit(1)
		}
	case "remove-check":
		checkID, configPath := "", ""
		if len(args) >= 2 {
			checkID = args[1]
		}
		if len(args) >= 3 {
			configPath = args[2]
		}
		if err := cli.RemoveCheck(ctx, checkID, configPath); err != nil {
			fmt.Fprintf(os.Stderr, "remove-check: %v\n", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", args[0])
		cli.PrintUsage(os.Stderr)
		os.Exit(1)
	}
}
