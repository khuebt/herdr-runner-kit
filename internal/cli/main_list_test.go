package cli

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/harness"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
	"github.com/khuebt/herdr-runner-kit/internal/wait"
)

// claudeMainIn registers a Claude main of owner whose transcript lives in
// the config folder config (under HOME) and the project folder of dir.
func claudeMainIn(t *testing.T, s *state.Store, config, dir, id, owner string) string {
	t.Helper()
	home, _ := os.UserHomeDir()
	transcript := filepath.Join(home, config, "projects", claudeProjectDir(dir), id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMainTranscript(id, transcript, owner); err != nil {
		t.Fatal(err)
	}
	return transcript
}

// stateSnapshot is every file of the state folder with its content and
// modification time, to prove a command changed nothing.
func stateSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		out[path] = info.ModTime().String() + "\x00" + string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func listMains(t *testing.T, args ...string) string {
	t.Helper()
	out, err := printMain(t, append([]string{"list"}, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// row returns the line of out that holds the short id of id.
func row(t *testing.T, out, id string) string {
	t.Helper()
	for line := range strings.SplitSeq(out, "\n") {
		if strings.Contains(line, id[:8]) {
			return line
		}
	}
	return ""
}

func TestMainListShowsConfigLabelAndState(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	const (
		plain  = "11111111-1111-4111-8111-111111111111"
		review = "22222222-2222-4222-8222-222222222222"
		docs   = "33333333-3333-4333-8333-333333333333"
		guess  = "44444444-4444-4444-8444-444444444444"
		other  = "55555555-5555-4555-8555-555555555555"
		pi     = "66666666-6666-4666-8666-666666666666"
	)
	claudeMainIn(t, s, ".claude", cwd, plain, cwd)
	claudeMainIn(t, s, ".claude2", cwd, review, task.LabelOwner(cwd, "review"))
	claudeMainIn(t, s, ".claude3", cwd, docs, task.LabelOwner(cwd, "docs"))
	// A main started in a subfolder: its folder is not the owner's.
	claudeMainIn(t, s, ".claude2", filepath.Join(cwd, "sub-dir"), guess, task.LabelOwner(cwd, "sub"))
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	claudeMainIn(t, s, ".claude", elsewhere, other, elsewhere)
	registeredMain(t, s, task.Pi, pi, task.LabelOwner(cwd, "pi"), cwd, time.Now())

	// review runs, launched by hrk main --exec; docs is served by a hook
	// although no hrk main --exec process runs: a restored pane.
	start, err := wait.ProcessStart(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMainLive(task.LabelOwner(cwd, "review"), state.MainLive{PID: os.Getpid(), ProcessStart: start}); err != nil {
		t.Fatal(err)
	}
	unlock, err := s.LockCursor(leaseName(task.LabelOwner(cwd, "docs")), autoarmHolder)
	if err != nil {
		t.Fatal(err)
	}
	unlock()

	before := stateSnapshot(t, s.Dir())
	out := listMains(t)
	if after := stateSnapshot(t, s.Dir()); len(after) != len(before) {
		t.Fatalf("list changed the state folder: %d files before, %d after", len(before), len(after))
	} else {
		for path, v := range before {
			if after[path] != v {
				t.Fatalf("list changed %s", path)
			}
		}
	}
	for _, want := range []struct{ id, fields string }{
		{plain, "claude ~/.claude 11111111 "},
		{review, "review claude ~/.claude2 22222222 "},
		{docs, "docs claude ~/.claude3 33333333 "},
		{guess, "/sub/dir (inferred) sub claude ~/.claude2"},
		{pi, "pi pi - 66666666 "},
	} {
		line := strings.Join(strings.Fields(row(t, out, want.id)), " ")
		if !strings.Contains(line, want.fields) || !strings.Contains(line, "hrk main ") || !strings.Contains(line, want.id) {
			t.Errorf("row of %s: %q, want %q and its resume command", want.id, line, want.fields)
		}
	}
	for id, state := range map[string]string{review: " running ", docs: " lost ", plain: " registered ", pi: " registered "} {
		if !strings.Contains(row(t, out, id), state) {
			t.Errorf("row of %s: %q, want state%s", id, row(t, out, id), state)
		}
	}
	if line := row(t, out, plain); !strings.HasPrefix(line, cwd+" ") || !strings.Contains(line, "cd "+harness.ShellQuote(cwd)+" && hrk main --exec --resume "+plain) {
		t.Errorf("unlabelled row: %q", line)
	}
	if !strings.Contains(row(t, out, pi), "--agent pi --exec --resume "+pi) {
		t.Errorf("pi row: %q", row(t, out, pi))
	}
	if row(t, out, other) != "" {
		t.Errorf("another repository's main is listed without --all:\n%s", out)
	}
	if !strings.Contains(listMains(t, "--all"), other[:8]) {
		t.Error("--all leaves out another repository's main")
	}
}

func TestMainResumeSetsTheSessionsClaudeConfig(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	home, _ := os.UserHomeDir()
	for _, dir := range []string{".claude", ".claude2", ".claude3"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const second, first = "77777777-7777-4777-8777-777777777777", "88888888-8888-4888-8888-888888888888"
	claudeMainIn(t, s, ".claude2", cwd, second, cwd)
	claudeMainIn(t, s, ".claude", cwd, first, task.LabelOwner(cwd, "a"))
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nprintf '%s\\n' \"${CLAUDE_CONFIG_DIR-unset}\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HRK_TEST_NEWS_COMMAND", "main")
	launch := func(env string, args ...string) string {
		t.Helper()
		t.Setenv("CLAUDE_CONFIG_DIR", env)
		if env == "unset" {
			_ = os.Unsetenv("CLAUDE_CONFIG_DIR")
		}
		out, err := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestMainNewsHookProcess$", "--", "--exec", "--resume"}, args...)...).Output()
		if err != nil {
			t.Fatalf("%s %q: %v", env, args, err)
		}
		return strings.TrimSpace(string(out))
	}
	for _, env := range []string{"unset", filepath.Join(home, ".claude3")} {
		if got := launch(env, second); got != filepath.Join(home, ".claude2") {
			t.Errorf("CLAUDE_CONFIG_DIR=%s: Claude ran with %s, want the session's ~/.claude2", env, got)
		}
		// Claude keeps its default account in ~/.claude.json, so the
		// default folder is reached without the variable.
		if got := launch(env, "--name", "a"); got != "unset" {
			t.Errorf("CLAUDE_CONFIG_DIR=%s: a ~/.claude session ran with %s", env, got)
		}
	}
	if got := launch("unset", second, "--claude-config", "claude2"); got != filepath.Join(home, ".claude2") {
		t.Errorf("--claude-config claude2: Claude ran with %s", got)
	}
	_, err := printMain(t, "--resume", second, "--claude-config", "claude3")
	if err == nil || !strings.Contains(err.Error(), filepath.Join(home, ".claude2")) || !strings.Contains(err.Error(), filepath.Join(home, ".claude3")) {
		t.Errorf("a contradicting --claude-config: %v, want a refusal naming both folders", err)
	}
	out, err := printMain(t, "--resume", second)
	if err != nil || !strings.HasPrefix(out, "CLAUDE_CONFIG_DIR="+harness.ShellQuote(filepath.Join(home, ".claude2"))+" ") {
		t.Errorf("printed resume does not carry the session's config: %s %v", out, err)
	}
}
