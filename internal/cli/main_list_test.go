package cli

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/config"
	"github.com/khuebt/herdr-runner-kit/internal/harness"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
	"github.com/khuebt/herdr-runner-kit/internal/telegram"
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
		piRoot = "99999999-9999-4999-8999-999999999999"
		fresh  = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		later  = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		shop   = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	)
	claudeMainIn(t, s, ".claude", cwd, plain, cwd)
	// Launched since, but no turn finished: no transcript recorded yet.
	if err := s.RecordMainTranscript(later, "", cwd); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMainTranscript(fresh, "", task.LabelOwner(cwd, "fresh")); err != nil {
		t.Fatal(err)
	}
	// An attached project's repository has a main of its own.
	shopPath := filepath.Join(t.TempDir(), "shop")
	if _, err := s.ReserveProject("shop", shopPath); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitProject("shop"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMainProjects(cwd, []string{"shop"}); err != nil {
		t.Fatal(err)
	}
	claudeMainIn(t, s, ".claude", shopPath, shop, shopPath)
	claudeMainIn(t, s, ".claude2", cwd, review, task.LabelOwner(cwd, "review"))
	claudeMainIn(t, s, ".claude3", cwd, docs, task.LabelOwner(cwd, "docs"))
	// A main started in a subfolder: its folder is not the owner's.
	claudeMainIn(t, s, ".claude2", filepath.Join(cwd, "sub-dir"), guess, task.LabelOwner(cwd, "sub"))
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	claudeMainIn(t, s, ".claude", elsewhere, other, elsewhere)
	registeredMain(t, s, task.Pi, pi, task.LabelOwner(cwd, "pi"), cwd, time.Now())
	// A stopped pi main of the owner whose Claude main runs.
	registeredMain(t, s, task.Pi, piRoot, cwd, cwd, time.Now())

	// review and the unlabelled Claude main run, launched by hrk main
	// --exec; docs is served by a hook although no hrk main --exec process
	// runs: a restored pane.
	start, err := wait.ProcessStart(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMainLive(task.LabelOwner(cwd, "review"), state.MainLive{PID: os.Getpid(), ProcessStart: start, Harness: "claude", SessionID: review}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMainLive(cwd, state.MainLive{PID: os.Getpid(), ProcessStart: start, Harness: "claude", SessionID: plain}); err != nil {
		t.Fatal(err)
	}
	unlock, err := s.LockCursor(leaseName(task.LabelOwner(cwd, "docs")), autoarmHolder)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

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
		{piRoot, "pi - 99999999 "},
		{fresh, "fresh claude - aaaaaaaa - registered"},
		{shop, "claude ~/.claude cccccccc "},
	} {
		line := strings.Join(strings.Fields(row(t, out, want.id)), " ")
		if !strings.Contains(line, want.fields) || !strings.Contains(line, "hrk main ") || !strings.Contains(line, want.id) {
			t.Errorf("row of %s: %q, want %q and its resume command", want.id, line, want.fields)
		}
	}
	if row(t, out, later) != "" || !strings.HasPrefix(row(t, out, fresh), cwd+" ") || strings.Contains(row(t, out, fresh), "inferred") {
		t.Errorf("a launch without a transcript hides the resumable session or has no folder:\n%s", out)
	}
	for id, state := range map[string]string{review: " running ", docs: " lost ", plain: " running ", pi: " registered ", piRoot: " registered "} {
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
	// The hook has exited: its lock file still names a live hrk process.
	unlock()
	if _, known := s.CursorHeld(leaseName(task.LabelOwner(cwd, "docs"))); known {
		if line := row(t, listMains(t), docs); !strings.Contains(line, " registered ") {
			t.Errorf("a released lease still shows lost: %q", line)
		}
	}
}

func TestMainListLostNeedsAnHrkHolder(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	const id = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	claudeMainIn(t, s, ".claude", cwd, id, cwd)
	unlock, err := s.LockCursor(leaseName(cwd), autoarmHolder)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if line := row(t, listMains(t), id); !strings.Contains(line, " lost ") {
		t.Fatalf("a hook holding the lease: %q, want lost", line)
	}
	// The PID in the lock file now belongs to another program.
	other := exec.CommandContext(t.Context(), "sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	lock := filepath.Join(s.Dir(), "cursor-"+leaseName(cwd)+".lock")
	if err := os.WriteFile(lock, []byte(autoarmHolder+" "+strconv.Itoa(other.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if line := row(t, listMains(t), id); !strings.Contains(line, " registered ") {
		t.Fatalf("a reused PID: %q, want registered", line)
	}
}

func TestASecondUnlabelledLaunchKeepsTheLiveRecord(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	start, err := wait.ProcessStart(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	running := state.MainLive{PID: os.Getpid(), ProcessStart: start, Harness: "claude"}
	if err := s.RecordMainLive(cwd, running); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	if _, err := exec.LookPath("claude"); err == nil {
		t.Skip("claude is installed in /usr/bin or /bin")
	}
	t.Setenv("HRK_TEST_NEWS_COMMAND", "main")
	launch := func(args ...string) error {
		return exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestMainNewsHookProcess$", "--", "--exec"}, args...)...).Run()
	}
	if launch() == nil {
		t.Fatal("a launch without claude on PATH succeeded")
	}
	if launch("--name", "b") == nil {
		t.Fatal("a labelled launch without claude on PATH succeeded")
	}
	if _, ok, err := s.ReadMainLive(task.LabelOwner(cwd, "b")); ok || err != nil {
		t.Errorf("a failed labelled launch recorded a process (%v)", err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := launch(); err != nil {
		t.Fatal(err)
	}
	if live, ok, err := s.ReadMainLive(cwd); err != nil || !ok || live != running {
		t.Errorf("the running main's record became %+v (%v, %v)", live, ok, err)
	}
}

func TestTelegramFollowsTheClaudeConfig(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{"HOME": home, "CLAUDE_CONFIG_DIR": filepath.Join(home, ".claude3")}
	getenv := func(key string) string { return env[key] }
	for _, tc := range []struct {
		config string
		set    bool
		want   string
	}{
		{filepath.Join(home, ".claude2"), true, filepath.Join(home, ".claude2")},
		{"", true, filepath.Join(home, ".claude")},
		{"", false, filepath.Join(home, ".claude3")},
	} {
		// No credentials exist, so Resolve names the plugin folder it read.
		_, err := telegram.Resolve(config.Telegram{}, claudeGetenv(getenv, tc.config, tc.set))
		if want := filepath.Join(tc.want, "channels", "telegram") + string(filepath.Separator); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("config %q (set %v): %v, want the plugin in %s", tc.config, tc.set, err, want)
		}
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
		out, err := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestMainNewsHookProcess$", "--", "--exec"}, args...)...).Output()
		if err != nil {
			t.Fatalf("%s %q: %v", env, args, err)
		}
		return strings.TrimSpace(string(out))
	}
	for _, env := range []string{"unset", filepath.Join(home, ".claude3")} {
		if got := launch(env, "--resume", second); got != filepath.Join(home, ".claude2") {
			t.Errorf("CLAUDE_CONFIG_DIR=%s: Claude ran with %s, want the session's ~/.claude2", env, got)
		}
		// Claude keeps its default account in ~/.claude.json, so the
		// default folder is reached without the variable.
		if got := launch(env, "--resume", "--name", "a"); got != "unset" {
			t.Errorf("CLAUDE_CONFIG_DIR=%s: a ~/.claude session ran with %s", env, got)
		}
	}
	if got := launch("unset", "--resume", second, "--claude-config", "claude2"); got != filepath.Join(home, ".claude2") {
		t.Errorf("--claude-config claude2: Claude ran with %s", got)
	}
	if got := launch("unset", "--claude-config", "claude2"); got != filepath.Join(home, ".claude2") {
		t.Errorf("a new main with --claude-config claude2 ran with %s", got)
	}
	_, err := printMain(t, "--resume", second, "--claude-config", "claude3")
	if err == nil || !strings.Contains(err.Error(), filepath.Join(home, ".claude2")) || !strings.Contains(err.Error(), filepath.Join(home, ".claude3")) {
		t.Errorf("a contradicting --claude-config: %v, want a refusal naming both folders", err)
	}
	out, err := printMain(t, "--resume", second)
	if err != nil || !strings.HasPrefix(out, "CLAUDE_CONFIG_DIR="+harness.ShellQuote(filepath.Join(home, ".claude2"))+" ") {
		t.Errorf("printed resume does not carry the session's config: %s %v", out, err)
	}
	// The recorded folder was renamed: the user's choice stands.
	if err := os.RemoveAll(filepath.Join(home, ".claude2", "projects")); err != nil {
		t.Fatal(err)
	}
	three := filepath.Join(home, ".claude3")
	if got := launch(three, "--resume", second); got != three {
		t.Errorf("a session whose recorded transcript is gone ran with %s, want CLAUDE_CONFIG_DIR kept", got)
	}
	if _, err := printMain(t, "--resume", second, "--claude-config", "claude3"); err != nil {
		t.Errorf("--claude-config for a session whose recorded transcript is gone: %v", err)
	}
}

// liveRecord records the test process as the main of owner.
func liveRecord(t *testing.T, s *state.Store, owner string, live state.MainLive) {
	t.Helper()
	start, err := wait.ProcessStart(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	live.PID, live.ProcessStart = os.Getpid(), start
	if err := s.RecordMainLive(owner, live); err != nil {
		t.Fatal(err)
	}
}

func TestMainListBindsTheLiveProcessToItsSession(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	const (
		a     = "e1111111-1111-4111-8111-111111111111"
		b     = "e2222222-2222-4222-8222-222222222222"
		fresh = "e3333333-3333-4333-8333-333333333333"
		pi    = "e4444444-4444-4444-8444-444444444444"
		omp   = "e5555555-5555-4555-8555-555555555555"
		old   = "e6666666-6666-4666-8666-666666666666"
	)
	// A runs; B was resumed beside it under another config and exited.
	claudeMainIn(t, s, ".claude", cwd, a, cwd)
	claudeMainIn(t, s, ".claude2", cwd, b, cwd)
	liveRecord(t, s, cwd, state.MainLive{Harness: "claude", SessionID: a})
	out := listMains(t)
	if !strings.Contains(row(t, out, a), " running ") || row(t, out, b) != "" {
		t.Errorf("the running session is not the row shown:\n%s", out)
	}
	// A launch that has not finished a turn runs; it is the row.
	if err := s.RecordMainTranscript(fresh, "", cwd); err != nil {
		t.Fatal(err)
	}
	liveRecord(t, s, cwd, state.MainLive{Harness: "claude", SessionID: fresh})
	out = listMains(t)
	if !strings.Contains(row(t, out, fresh), " running ") || row(t, out, a) != "" {
		t.Errorf("a running launch without a transcript:\n%s", out)
	}
	// A process recorded for another agent or another session is not this one's.
	pidOwner := task.LabelOwner(cwd, "agents")
	registeredMain(t, s, task.Pi, pi, pidOwner, cwd, time.Now())
	registeredMain(t, s, task.Omp, omp, pidOwner, cwd, time.Now())
	liveRecord(t, s, pidOwner, state.MainLive{Harness: task.Pi, SessionID: pi})
	out = listMains(t)
	if !strings.Contains(row(t, out, pi), " running ") || !strings.Contains(row(t, out, omp), " registered ") {
		t.Errorf("pi runs, omp does not:\n%s", out)
	}
	liveRecord(t, s, pidOwner, state.MainLive{Harness: task.Pi, SessionID: omp})
	if out = listMains(t); strings.Contains(row(t, out, pi), " running ") || strings.Contains(row(t, out, omp), " running ") {
		t.Errorf("a pi process recorded with an omp session id marks a main running:\n%s", out)
	}
	// A record from an older version names no agent and no session: neither
	// running nor lost, even with a hook holding the lease.
	legacy := task.LabelOwner(cwd, "legacy")
	claudeMainIn(t, s, ".claude", cwd, old, legacy)
	liveRecord(t, s, legacy, state.MainLive{})
	registeredMain(t, s, task.Pi, "e7777777-7777-4777-8777-777777777777", legacy, cwd, time.Now())
	unlock, err := s.LockCursor(leaseName(legacy), autoarmHolder)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	out = listMains(t)
	if !strings.Contains(row(t, out, old), " registered ") || !strings.Contains(row(t, out, "e7777777-"), " registered ") {
		t.Errorf("legacy evidence counted:\n%s", out)
	}
}

func TestMainListPrefersAnAvailableTranscript(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	const older, newer = "f1111111-1111-4111-8111-111111111111", "f2222222-2222-4222-8222-222222222222"
	claudeMainIn(t, s, ".claude", cwd, older, cwd)
	gone := claudeMainIn(t, s, ".claude2", cwd, newer, cwd)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	out := listMains(t)
	if !strings.Contains(row(t, out, older), " registered ") || row(t, out, newer) != "" {
		t.Errorf("the row is not the session whose transcript exists:\n%s", out)
	}
	only := task.LabelOwner(cwd, "only")
	const lone = "f3333333-3333-4333-8333-333333333333"
	if err := os.Remove(claudeMainIn(t, s, ".claude2", cwd, lone, only)); err != nil {
		t.Fatal(err)
	}
	if line := row(t, listMains(t), lone); !strings.Contains(line, " stale ") {
		t.Errorf("a session whose transcript is gone: %q, want stale", line)
	}
}

func TestMainListSurvivesABrokenLease(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	const id = "f4444444-4444-4444-8444-444444444444"
	claudeMainIn(t, s, ".claude", cwd, id, cwd)
	lock := filepath.Join(s.Dir(), "cursor-"+leaseName(cwd)+".lock")
	if err := os.Symlink(lock, lock); err != nil {
		t.Fatal(err)
	}
	if line := row(t, listMains(t), id); !strings.Contains(line, " registered ") {
		t.Errorf("a self-referencing lease link: %q", line)
	}
}

func TestADamagedDeliveryRecordBlocksOnlyALabel(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{cwd, task.LabelOwner(cwd, "b")} {
		if err := os.WriteFile(filepath.Join(s.Dir(), "main-news-"+state.CursorName(owner)+".json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HRK_TEST_NEWS_COMMAND", "main")
	launch := func(args ...string) error {
		return exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestMainNewsHookProcess$", "--", "--exec"}, args...)...).Run()
	}
	if err := launch(); err != nil {
		t.Errorf("an unlabelled Claude launch beside a damaged delivery record: %v", err)
	}
	if launch("--name", "b") == nil {
		t.Error("a labelled launch ignored a damaged delivery record it cannot check")
	}
}

func TestADefaultAccountResumeRunsWithoutTheVariable(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	// HOME is a link; the transcript was recorded under the physical path.
	physical := filepath.Join(t.TempDir(), "real home")
	link := filepath.Join(t.TempDir(), "home link")
	for _, dir := range []string{".claude", ".claude2"} {
		if err := os.MkdirAll(filepath.Join(physical, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(physical, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", physical)
	const def, other = "f5555555-5555-4555-8555-555555555555", "f6666666-6666-4666-8666-666666666666"
	claudeMainIn(t, s, ".claude", cwd, def, cwd)
	claudeMainIn(t, s, ".claude2", cwd, other, task.LabelOwner(cwd, "two"))
	t.Setenv("HOME", link)
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nprintf '%s\\n' \"${CLAUDE_CONFIG_DIR-unset}\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HRK_TEST_NEWS_COMMAND", "main")
	for _, env := range []string{filepath.Join(link, ".claude"), filepath.Join(physical, ".claude"), filepath.Join(link, ".claude2")} {
		t.Setenv("CLAUDE_CONFIG_DIR", env)
		out, err := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMainNewsHookProcess$", "--", "--exec", "--resume", def).Output()
		if got := strings.TrimSpace(string(out)); err != nil || got != "unset" {
			t.Errorf("CLAUDE_CONFIG_DIR=%s: a ~/.claude session ran with %s (%v)", env, got, err)
		}
		printed, err := printMain(t, "--resume", def)
		if err != nil || !strings.Contains(printed, "'unset CLAUDE_CONFIG_DIR; ") {
			t.Errorf("CLAUDE_CONFIG_DIR=%s: the printed ~/.claude resume keeps the variable: %s (%v)", env, printed, err)
		}
	}
	// A matching shell still prints the folder, for a paste in another shell.
	two := filepath.Join(physical, ".claude2")
	t.Setenv("CLAUDE_CONFIG_DIR", two)
	if printed, err := printMain(t, "--resume", other); err != nil || !strings.HasPrefix(printed, "CLAUDE_CONFIG_DIR="+harness.ShellQuote(two)+" ") {
		t.Errorf("a printed resume in a matching shell: %s (%v)", printed, err)
	}
}
