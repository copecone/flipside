package main

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/copecone/flipside/internal/backend"
	"github.com/copecone/flipside/internal/config"
)

var version = "0.1.0"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	exePath, _ := os.Executable()
	var exitCode int

	if shouldRunAsBackend(os.Args, exePath, os.Getenv("DEVICE_URI")) {
		runner := backend.NewRunner()
		exitCode = runner.Run(ctx, os.Args)
	} else {
		cli := NewCLI()
		exitCode = cli.Run(ctx, os.Args[1:])
	}

	os.Exit(exitCode)
}

func shouldRunAsBackend(args []string, exePath, deviceURI string) bool {
	if len(args) == 0 {
		return false
	}
	// Invoked via /usr/lib/cups/backend/flipside (or /usr/libexec/cups/backend/flipside)
	// or CUPS set argv[0] to the flipside:// Device URI.
	if isCupsBackendPath(exePath) || isCupsBackendPath(args[0]) {
		return true
	}
	if strings.HasPrefix(args[0], config.Scheme+"://") {
		return true
	}
	// Fallback detection when invoked with standard CUPS 5- or 6-arg job signature and DEVICE_URI.
	if (len(args) == 6 || len(args) == 7) && deviceURI != "" && !isKnownCLISubcommand(args[1]) {
		if isDigits(args[1]) && isDigits(args[4]) {
			return true
		}
	}
	return false
}

func isCupsBackendPath(p string) bool {
	if p == "" {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(p))
	return strings.Contains(clean, "/cups/backend/")
}

func isKnownCLISubcommand(s string) bool {
	switch s {
	case "install", "uninstall", "wrap", "unwrap", "list", "doctor", "test-pdf", "preview-dialog", "version", "help", "-h", "--help", "--version":
		return true
	default:
		return false
	}
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
