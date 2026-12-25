package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/feytox/penguin-bot/internal/capture"
	"github.com/feytox/penguin-bot/internal/client"
)

func main() {
	if err := execute(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func execute(args []string) error {
	if len(args) == 0 {
		printUsage()

		return errors.New("subcommand required")
	}

	switch args[0] {
	case "setup":
		return runSetup(args[1:])
	case "start":
		return runStart(args[1:])
	case "stop":
		return runStop(args[1:])
	case "status":
		return runStatus(args[1:])
	case "run":
		return runForeground(args[1:])
	case "-h", "--help", "help":
		printUsage()

		return nil
	default:
		printUsage()

		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, "usage: penguin-client <setup|start|stop|status|run> [flags]")
}

func resolveConfigPath(flagVal string) (string, error) {
	if flagVal != "" {
		return flagVal, nil
	}

	return client.DefaultConfigPath()
}

func runSetup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	serverURL := fs.String("server", "", "websocket server URL (ws:// or wss://)")
	token := fs.String("token", "", "client bearer token")
	pin := fs.String("pin", "", "server TLS certificate SHA-256 fingerprint")
	configPathFlag := fs.String("config", "", "config file path")

	if err := fs.Parse(args); err != nil {
		return err
	}

	configPath, err := resolveConfigPath(*configPathFlag)
	if err != nil {
		return err
	}

	cfg := client.Config{
		ServerURL:  *serverURL,
		Token:      *token,
		CertSHA256: *pin,
	}

	if err := client.SaveConfig(configPath, cfg); err != nil {
		return err
	}

	fmt.Printf("saved config to %s\n", configPath)

	return nil
}

func runStart(args []string) error {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	configPathFlag := fs.String("config", "", "config file path")
	runtimeDirFlag := fs.String("runtime-dir", "", "runtime directory for pid and log files")

	if err := fs.Parse(args); err != nil {
		return err
	}

	configPath, err := resolveConfigPath(*configPathFlag)
	if err != nil {
		return err
	}

	mgr, err := client.NewDaemonManager(*runtimeDirFlag)
	if err != nil {
		return err
	}

	pid, err := mgr.Start(configPath)
	if errors.Is(err, client.ErrAlreadyRunning) {
		fmt.Printf("already running (pid %d)\n", pid)

		return nil
	}

	if err != nil {
		return err
	}

	fmt.Printf("started (pid %d)\n", pid)

	return nil
}

func runStop(args []string) error {
	fs := flag.NewFlagSet("stop", flag.ContinueOnError)
	runtimeDirFlag := fs.String("runtime-dir", "", "runtime directory for pid and log files")

	if err := fs.Parse(args); err != nil {
		return err
	}

	mgr, err := client.NewDaemonManager(*runtimeDirFlag)
	if err != nil {
		return err
	}

	pid, err := mgr.Stop()
	if errors.Is(err, client.ErrNotRunning) {
		fmt.Println("not running")

		return nil
	}

	if err != nil {
		return err
	}

	fmt.Printf("stopped (pid %d)\n", pid)

	return nil
}

func runStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	runtimeDirFlag := fs.String("runtime-dir", "", "runtime directory for pid and log files")

	if err := fs.Parse(args); err != nil {
		return err
	}

	mgr, err := client.NewDaemonManager(*runtimeDirFlag)
	if err != nil {
		return err
	}

	running, pid, err := mgr.Status()
	if err != nil {
		return err
	}

	if !running {
		fmt.Println("stopped")

		return nil
	}

	fmt.Printf("running (pid %d)\n", pid)

	return nil
}

func runForeground(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	configPathFlag := fs.String("config", "", "config file path")
	runtimeDirFlag := fs.String("runtime-dir", "", "runtime directory for pid and log files")

	if err := fs.Parse(args); err != nil {
		return err
	}

	configPath, err := resolveConfigPath(*configPathFlag)
	if err != nil {
		return err
	}

	cfg, err := client.LoadConfig(configPath)
	if err != nil {
		return err
	}

	mgr, err := client.NewDaemonManager(*runtimeDirFlag)
	if err != nil {
		return err
	}

	pid := os.Getpid()
	if writeErr := mgr.WritePID(pid); writeErr != nil {
		return writeErr
	}

	defer func() {
		_ = mgr.RemovePID(pid)
	}()

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	runner, err := client.NewRunner(cfg, capture.NewKWinCapturer(), logger)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	return runner.Run(ctx)
}
