package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"

	"github.com/salacoste/threads-instagram-mcp-enrichment-byok/internal/adapters"
	"github.com/salacoste/threads-instagram-mcp-enrichment-byok/internal/mcp"
	"github.com/salacoste/threads-instagram-mcp-enrichment-byok/internal/server"
)

var (
	version = "1.0.0"
	commit  = "dev"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if hasForbiddenRawAPIKeyFlag(args) {
		_, _ = fmt.Fprintln(stderr, "error: passing raw --api-key in command-line arguments is forbidden (leaks via process table); use --api-key-env, --api-key-file, or --api-key-stdin")
		return 2
	}

	if len(args) == 0 {
		printRootUsage(stderr)
		return 2
	}

	switch args[0] {
	case "serve":
		return runServe(args[1:], stdin, stderr)
	case "mcp":
		return runMCP(args[1:], stdin, stdout, stderr)
	case "version", "--version", "-v":
		_, _ = fmt.Fprintf(stdout, "threads-instagram-mcp-enrichment-byok %s (commit %s, %s %s/%s)\n",
			version, commit, runtime.Version(), runtime.GOOS, runtime.GOARCH)
		return 0
	case "help", "-h", "--help":
		printRootUsage(stdout)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "error: unknown subcommand %q\n\n", args[0])
		printRootUsage(stderr)
		return 2
	}
}

func hasForbiddenRawAPIKeyFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		trimmed := strings.TrimSpace(arg)
		if trimmed == "--api-key" || trimmed == "-api-key" ||
			strings.HasPrefix(trimmed, "--api-key=") || strings.HasPrefix(trimmed, "-api-key=") {
			return true
		}
	}
	return false
}

func printRootUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `threads-instagram-mcp-enrichment-byok — Neutral /v1 BYOK enrichment sidecar & standalone MCP server

Usage:
  threads-instagram-mcp-enrichment-byok <command> [flags]

Commands:
  serve     Run the hardened /v1 JSON HTTP(S) sidecar for threads-instagram-mcp
  mcp       Run as a standalone newline-delimited JSON-RPC 2.0 stdio MCP server
  version   Print version and build metadata

Run "<command> --help" for command-specific flags.
`)
}

func runServe(args []string, stdin io.Reader, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)

	listen := fs.String("listen", "127.0.0.1:8787", "HTTP/HTTPS listen address")
	adapterName := fs.String("adapter", "mock", "Upstream adapter: mock|modash|hypeauditor|apify|dwh")
	apiKeyEnv := fs.String("api-key-env", "", "Environment variable name holding the sidecar Bearer API key")
	apiKeyFile := fs.String("api-key-file", "", "Path to file containing the sidecar Bearer API key")
	apiKeyStdin := fs.Bool("api-key-stdin", false, "Read the sidecar Bearer API key from stdin")
	allowUnauthLoopback := fs.Bool("allow-unauthenticated-loopback", false, "Explicitly permit unauthenticated requests on loopback listen addresses only")
	rateLimitRPS := fs.Float64("rate-limit-rps", 10, "Per-IP rate limit in requests per second")
	tlsCert := fs.String("tls-cert", "", "Optional TLS certificate PEM path")
	tlsKey := fs.String("tls-key", "", "Optional TLS private key PEM path")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	apiKey, err := resolveAPIKey(*apiKeyEnv, *apiKeyFile, *apiKeyStdin, stdin)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	adapter, err := adapters.NewFromEnv(*adapterName)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: initialize adapter %q: %v\n", *adapterName, err)
		return 1
	}

	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	srv, err := server.New(server.Config{
		ListenAddr:                  *listen,
		APIKey:                      apiKey,
		AllowUnauthenticatedLoopback: *allowUnauthLoopback,
		RateLimitRPS:                *rateLimitRPS,
		TLSCertFile:                 *tlsCert,
		TLSKeyFile:                  *tlsKey,
		Logger:                      logger,
	}, adapter)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: configure server: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := srv.Run(ctx); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: server exited: %v\n", err)
		return 1
	}
	return 0
}

func runMCP(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)

	adapterName := fs.String("adapter", "mock", "Upstream adapter: mock|modash|hypeauditor|apify|dwh")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	adapter, err := adapters.NewFromEnv(*adapterName)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: initialize adapter %q: %v\n", *adapterName, err)
		return 1
	}

	srv, err := mcp.NewServer(adapter, version)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: initialize mcp server: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := srv.ServeStdio(ctx, stdin, stdout); err != nil && !errors.Is(err, context.Canceled) {
		_, _ = fmt.Fprintf(stderr, "error: mcp server exited: %v\n", err)
		return 1
	}
	return 0
}

func resolveAPIKey(envName, filePath string, fromStdin bool, stdin io.Reader) (string, error) {
	sources := 0
	if strings.TrimSpace(envName) != "" {
		sources++
	}
	if strings.TrimSpace(filePath) != "" {
		sources++
	}
	if fromStdin {
		sources++
	}
	if sources > 1 {
		return "", errors.New("specify at most one of --api-key-env, --api-key-file, or --api-key-stdin")
	}
	if sources == 0 {
		return "", nil
	}

	if env := strings.TrimSpace(envName); env != "" {
		val := strings.TrimSpace(os.Getenv(env))
		if val == "" {
			return "", fmt.Errorf("environment variable %q is unset or empty", env)
		}
		return val, nil
	}
	if fp := strings.TrimSpace(filePath); fp != "" {
		raw, err := os.ReadFile(fp)
		if err != nil {
			return "", fmt.Errorf("read --api-key-file: %w", err)
		}
		val := strings.TrimSpace(string(raw))
		if val == "" {
			return "", errors.New("--api-key-file is empty")
		}
		return val, nil
	}

	raw, err := io.ReadAll(io.LimitReader(stdin, 4096))
	if err != nil {
		return "", fmt.Errorf("read --api-key-stdin: %w", err)
	}
	val := strings.TrimSpace(string(raw))
	if val == "" {
		return "", errors.New("--api-key-stdin received empty input")
	}
	return val, nil
}
