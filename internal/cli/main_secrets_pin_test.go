package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stubBinary copies a real executable, because a script is skipped on purpose.
func stubBinary(t *testing.T, path string) {
	t.Helper()
	truePath, err := exec.LookPath("true")
	if err != nil {
		t.Skip("no true binary")
	}
	data, err := os.ReadFile(truePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeTrust(t *testing.T, home, body string) {
	t.Helper()
	dir := filepath.Join(home, ".agentkit")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trust.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestWarnStalePin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, "claude-2")
	stubBinary(t, bin)
	resolved, _ := filepath.EvalSymlinks(bin)
	sum, _ := fileSHA256(resolved)
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	pin := func(paths, hash, at, hint string) {
		writeTrust(t, home, `{"adapters":{"claude":{"paths":["`+paths+`"],"hash":"`+hash+`","versionHint":"`+hint+`","pinnedAt":"`+at+`"}}}`)
	}
	run := func() string {
		var b bytes.Buffer
		warnStalePin(&b, "claude", bin)
		return b.String()
	}
	if got := run(); got != "" {
		t.Fatalf("no trust file: %q", got)
	}
	pin(resolved, sum, past, "1.0.0")
	if got := run(); got != "" {
		t.Fatalf("matching pin: %q", got)
	}
	pin("/old/1.0.0", "sha256:aa", past, "1.0.0")
	got := run()
	for _, want := range []string{"pin for claude is 1.0.0", "running binary is true (GNU coreutils)", "ak secrets trust claude --refresh"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	// The file is newer than the pin, so an in-place update is hashed and found.
	pin(resolved, "sha256:aa", past, "")
	if !strings.Contains(run(), "unknown version") {
		t.Fatal("in-place update not flagged")
	}
	// Older than the pin: the hash is not computed, so a wrong hash is not read.
	pin(resolved, "sha256:aa", future, "1.0.0")
	if got := run(); got != "" {
		t.Fatalf("file older than the pin was hashed: %q", got)
	}
	writeTrust(t, home, `{"adapters":{"codex":{"paths":["/x"],"hash":"sha256:aa"}}}`)
	if got := run(); got != "" {
		t.Fatalf("other adapter: %q", got)
	}
	script := filepath.Join(home, "claude-js")
	if err := os.WriteFile(script, []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	pin("/old/1.0.0", "sha256:aa", past, "1.0.0")
	var b bytes.Buffer
	warnStalePin(&b, "claude", script)
	if b.Len() != 0 {
		t.Fatalf("script warned: %q", b.String())
	}
}

func TestDoctorSecretsPinLine(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := t.TempDir()
	stubBinary(t, filepath.Join(bin, "claude"))
	t.Setenv("PATH", bin)
	if _, found := checkSecretsPin(); found {
		t.Fatal("line shown without a trust file")
	}
	writeTrust(t, home, `{"adapters":{"claude":{"paths":["/old/1.0.0"],"hash":"sha256:aa","versionHint":"1.0.0"}}}`)
	r, found := checkSecretsPin()
	if !found || r.level != "warn" || !strings.Contains(r.fix, "ak secrets trust claude --refresh") {
		t.Fatalf("stale pin: %+v found=%v", r, found)
	}
}

// The pre-exec warning of `main --exec` runs in a child, because the command
// replaces its process with claude.
func TestMainExecWarnsOfAStalePin(t *testing.T) {
	mainLaunchEnv(t)
	home := os.Getenv("HOME")
	bin := t.TempDir()
	stubBinary(t, filepath.Join(bin, "claude"))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	writeTrust(t, home, `{"adapters":{"claude":{"paths":["/old/1.0.0"],"hash":"sha256:aa","versionHint":"1.0.0"}}}`)
	t.Setenv("HRK_TEST_NEWS_COMMAND", "main")
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMainNewsHookProcess$", "--", "--exec")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	_ = cmd.Run()
	if !strings.Contains(stderr.String(), "ak secrets trust claude --refresh") {
		t.Fatalf("main --exec did not warn: %q", stderr.String())
	}
}
