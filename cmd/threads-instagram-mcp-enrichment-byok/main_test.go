package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLI_RejectsRawAPIKeyFlagWithoutEcho(t *testing.T) {
	const forbiddenSecret = "EXAMPLE_SECRET_SHOULD_NEVER_ECHO"
	cases := [][]string{
		{"serve", "--api-key=" + forbiddenSecret},
		{"serve", "--api-key", forbiddenSecret},
		{"serve", "-api-key=" + forbiddenSecret},
		{"--api-key=" + forbiddenSecret},
	}

	for _, args := range cases {
		var stdout, stderr bytes.Buffer
		code := run(args, strings.NewReader(""), &stdout, &stderr)
		if code != 2 {
			t.Fatalf("args %v: got exit code %d, want 2", args, code)
		}
		if strings.Contains(stderr.String(), forbiddenSecret) || strings.Contains(stdout.String(), forbiddenSecret) {
			t.Fatalf("args %v: raw API key echoed in output!", args)
		}
	}
}

func TestCLI_VersionAndMCPMode(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"version"}, strings.NewReader(""), &stdout, &stderr); code != 0 {
		t.Fatalf("version exited %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "threads-instagram-mcp-enrichment-byok") {
		t.Fatalf("unexpected version output: %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	mcpReq := `{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"
	if code := run([]string{"mcp", "--adapter=mock"}, strings.NewReader(mcpReq), &stdout, &stderr); code != 0 {
		t.Fatalf("mcp exited %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"result":{}`) {
		t.Fatalf("unexpected mcp stdout: %s", stdout.String())
	}
}

func TestResolveAPIKey_Sources(t *testing.T) {
	t.Setenv("EXAMPLE_UNIT_API_KEY", "EXAMPLE_ENV_KEY_VALUE")
	got, err := resolveAPIKey("EXAMPLE_UNIT_API_KEY", "", false, strings.NewReader(""))
	if err != nil || got != "EXAMPLE_ENV_KEY_VALUE" {
		t.Fatalf("env resolve failed: got=%q err=%v", got, err)
	}

	dir := t.TempDir()
	keyFile := filepath.Join(dir, "api.key")
	if err := os.WriteFile(keyFile, []byte("EXAMPLE_FILE_KEY_VALUE\n"), 0o600); err != nil {
		t.Fatalf("write key file: %v", err)
	}
	got, err = resolveAPIKey("", keyFile, false, strings.NewReader(""))
	if err != nil || got != "EXAMPLE_FILE_KEY_VALUE" {
		t.Fatalf("file resolve failed: got=%q err=%v", got, err)
	}

	got, err = resolveAPIKey("", "", true, strings.NewReader("EXAMPLE_STDIN_KEY_VALUE\n"))
	if err != nil || got != "EXAMPLE_STDIN_KEY_VALUE" {
		t.Fatalf("stdin resolve failed: got=%q err=%v", got, err)
	}

	if _, err := resolveAPIKey("EXAMPLE_UNIT_API_KEY", keyFile, false, strings.NewReader("")); err == nil {
		t.Fatal("expected error when multiple key sources are specified")
	}
}
