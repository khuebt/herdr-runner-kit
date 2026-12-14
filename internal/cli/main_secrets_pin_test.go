package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWarnStalePin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, "claude-2")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho '2.0.0 (Claude Code)'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(bin)
	sum, _ := fileSHA256(resolved)
	trust := func(body string) {
		dir := filepath.Join(home, ".agentkit")
		_ = os.MkdirAll(dir, 0o755)
		if err := os.WriteFile(filepath.Join(dir, "trust.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func() string {
		var b bytes.Buffer
		warnStalePin(&b, "claude", bin)
		return b.String()
	}
	if got := run(); got != "" {
		t.Fatalf("no trust file: %q", got)
	}
	trust(`{"adapters":{"claude":{"paths":["` + resolved + `"],"hash":"` + sum + `","versionHint":"1.0.0"}}}`)
	if got := run(); got != "" {
		t.Fatalf("matching pin: %q", got)
	}
	trust(`{"adapters":{"claude":{"paths":["/old/1.0.0"],"hash":"sha256:aa","versionHint":"1.0.0"}}}`)
	got := run()
	for _, want := range []string{"pin for claude is 1.0.0", "2.0.0 (Claude Code)", "ak secrets trust claude --refresh"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	trust(`{"adapters":{"claude":{"paths":["` + resolved + `"],"hash":"sha256:aa"}}}`)
	if !strings.Contains(run(), "unknown version") {
		t.Fatal("in-place update not flagged")
	}
	trust(`{"adapters":{"codex":{"paths":["/x"],"hash":"sha256:aa"}}}`)
	if got := run(); got != "" {
		t.Fatalf("other adapter: %q", got)
	}
}
