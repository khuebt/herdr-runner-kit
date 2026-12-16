package cli

import (
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

	// review runs, as hrk main --exec recorded it: the list does not say so.
	liveRecord(t, s, task.LabelOwner(cwd, "review"))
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
	for id, state := range map[string]string{review: " registered ", docs: " registered ", plain: " registered ", pi: " registered ", piRoot: " registered "} {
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

func TestAFailedLaunchKeepsTheLiveRecord(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	owner := task.LabelOwner(cwd, "b")
	exited := state.MainLive{PID: os.Getpid(), ProcessStart: "an exited process"}
	if err := s.RecordMainLive(owner, exited); err != nil {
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
	if launch("--name", "b") == nil {
		t.Fatal("a labelled launch without claude on PATH succeeded")
	}
	if live, ok, err := s.ReadMainLive(owner); err != nil || !ok || live != exited {
		t.Errorf("a failed launch replaced the record: %+v (%v, %v)", live, ok, err)
	}
	// An unlabelled main records nothing, as before.
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := launch(); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ReadMainLive(cwd); ok || err != nil {
		t.Errorf("an unlabelled launch recorded a process (%v)", err)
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
func liveRecord(t *testing.T, s *state.Store, owner string) {
	t.Helper()
	start, err := wait.ProcessStart(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMainLive(owner, state.MainLive{PID: os.Getpid(), ProcessStart: start}); err != nil {
		t.Fatal(err)
	}
}

// states maps each listed session, by the start of its id, to its state.
func states(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for line := range strings.SplitSeq(listMains(t), "\n") {
		f := strings.Fields(line)
		for i, v := range f {
			if v == "registered" || v == "stale" {
				// ACTIVE is a date and time, or - without a transcript.
				if f[i-1] == "-" {
					out[f[i-2]] = v
				} else {
					out[f[i-3]] = v
				}
			}
		}
	}
	return out
}

func TestMainListAfterASessionChange(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	const (
		first   = "e8888888-8888-4888-8888-888888888888"
		second  = "e9999999-9999-4999-8999-999999999999"
		launch  = "eaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		cleared = "ebbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	)
	// pi's /new registers a new session in the same process.
	registeredMain(t, s, task.Pi, first, cwd, cwd, time.Now())
	registeredMain(t, s, task.Pi, second, cwd, cwd, time.Now().Add(time.Second))
	out := listMains(t)
	if row(t, out, first) != "" || !strings.Contains(row(t, out, second), " registered ") || !strings.Contains(row(t, out, second), "--resume "+second) {
		t.Errorf("after pi's /new:\n%s", out)
	}
	// /clear in a running Claude main links the new session to the launch.
	owner := task.LabelOwner(cwd, "c")
	claudeMainIn(t, s, ".claude", cwd, launch, owner)
	liveRecord(t, s, owner)
	transcript := claudeMainIn(t, s, ".claude", cwd, cleared, owner)
	if err := s.RecordParkedMain(cleared, transcript, owner, launch); err != nil {
		t.Fatal(err)
	}
	out = listMains(t)
	if row(t, out, launch) != "" || !strings.Contains(row(t, out, cleared), " registered ") || !strings.Contains(row(t, out, cleared), "--resume "+cleared) {
		t.Errorf("after /clear:\n%s", out)
	}
}

func TestClaudeConfigThatLinksTheSessionIsAccepted(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	home, _ := os.UserHomeDir()
	const id = "ed000000-0000-4000-8000-000000000000"
	claudeMainIn(t, s, ".claude2", cwd, id, cwd)
	if err := os.MkdirAll(filepath.Join(home, ".claude4"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".claude2", "projects"), filepath.Join(home, ".claude4", "projects")); err != nil {
		t.Fatal(err)
	}
	out, err := printMain(t, "--resume", id, "--claude-config", "claude4")
	if err != nil || !strings.HasPrefix(out, "CLAUDE_CONFIG_DIR="+harness.ShellQuote(filepath.Join(home, ".claude4"))+" ") {
		t.Errorf("a config folder whose projects link holds the session: %s %v", out, err)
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

func TestMainListOnlyReadsAndShowsKnownStates(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	const known, gone = "ee000000-0000-4000-8000-000000000001", "ee000000-0000-4000-8000-000000000002"
	claudeMainIn(t, s, ".claude", cwd, known, cwd)
	liveRecord(t, s, task.LabelOwner(cwd, "g"))
	if err := os.Remove(claudeMainIn(t, s, ".claude2", cwd, gone, task.LabelOwner(cwd, "g"))); err != nil {
		t.Fatal(err)
	}
	before := stateSnapshot(t, s.Dir())
	got := states(t)
	if !maps.Equal(got, map[string]string{known[:8]: "registered", gone[:8]: "stale"}) {
		t.Errorf("states %v", got)
	}
	if after := stateSnapshot(t, s.Dir()); !maps.Equal(before, after) {
		t.Error("list wrote to the state folder, or created a lock file")
	}
}

func TestMainResumeOfASessionNamedList(t *testing.T) {
	mainLaunchEnv(t)
	out, err := printMain(t, "--resume", "list")
	if err != nil || !strings.HasSuffix(out, " --resume list\n") {
		t.Errorf("--resume list: %s %v", out, err)
	}
	if out, err := printMain(t, "list"); err != nil || !strings.Contains(out, "no main session is registered here") {
		t.Errorf("hrk main list: %s %v", out, err)
	}
	if _, err := printMain(t, "list", "--exec"); err == nil {
		t.Error("hrk main list --exec was accepted")
	}
	if _, err := printMain(t, "--all"); err == nil {
		t.Error("--all without list was accepted")
	}
}

func TestMainResumeShowsAnUnreadableTranscript(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	const id = "ee000000-0000-4000-8000-000000000003"
	transcript := claudeMainIn(t, s, ".claude2", cwd, id, cwd)
	dir := filepath.Dir(transcript)
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := printMain(t, "--resume", id); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("a transcript that cannot be read: %v, want the error", err)
	}
	if got := states(t); got[id[:8]] != "registered" {
		t.Errorf("an unreadable transcript is listed as %v", got)
	}
}

// A launch records no transcript: the path is used for the config folder,
// and only the Stop hook after a real turn records it.
func TestMainResumeByPathRecordsNoTranscript(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	home, _ := os.UserHomeDir()
	const id = "ee000000-0000-4000-8000-000000000004"
	transcript := filepath.Join(home, ".claude3", "projects", claudeProjectDir(cwd), id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nprintf '%s\\n' \"${CLAUDE_CONFIG_DIR-unset}\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HRK_TEST_NEWS_COMMAND", "main")
	out, err := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMainNewsHookProcess$", "--", "--exec", "--resume", transcript).Output()
	if got := strings.TrimSpace(string(out)); err != nil || got != filepath.Join(home, ".claude3") {
		t.Fatalf("resume by path ran Claude with %s (%v)", got, err)
	}
	sessions, err := s.ClaudeMainSessions()
	if err != nil || len(sessions) != 1 || sessions[0].ID != id || sessions[0].Transcript != "" {
		t.Fatalf("registered %+v (%v), want the session without a transcript", sessions, err)
	}
}

func TestAResumeByAWrongPathKeepsTheRecordedTranscript(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	home, _ := os.UserHomeDir()
	const id = "ef000000-0000-4000-8000-000000000001"
	recorded := claudeMainIn(t, s, ".claude2", cwd, id, cwd)
	backup := filepath.Join(home, "bak", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(backup), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backup, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HRK_TEST_NEWS_COMMAND", "main")
	in := func(config string) string {
		return filepath.Join(home, config, "projects", claudeProjectDir(cwd), id+".jsonl")
	}
	for _, p := range []string{in(".claude4"), in(".claude6"), in(".claude7")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(in(".claude4"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(in(".claude6"), []byte("{}\n"), 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(in(".claude7"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Missing, a copy outside projects, empty, unreadable and a directory.
	for _, path := range []string{in(".claude3"), backup, in(".claude4"), in(".claude6"), in(".claude7")} {
		_ = exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMainNewsHookProcess$", "--", "--exec", "--resume", path).Run()
		sessions, err := s.ClaudeMainSessions()
		if err != nil || len(sessions) != 1 || sessions[0].Transcript != recorded {
			t.Errorf("--resume %s: registered %+v (%v), want %s kept", path, sessions, err, recorded)
		}
	}
	if line := strings.Join(strings.Fields(row(t, listMains(t), id)), " "); !strings.Contains(line, " ~/.claude2 ") || strings.Contains(line, "inferred") {
		t.Errorf("row %q", line)
	}
	if out, err := printMain(t, "--resume"); err != nil || !strings.HasSuffix(out, " --resume "+id+"\n") {
		t.Errorf("--resume: %s %v", out, err)
	}
}

func TestAConfigFolderReplacedByAFileIsMissing(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	home, _ := os.UserHomeDir()
	const id = "ef000000-0000-4000-8000-000000000002"
	claudeMainIn(t, s, ".claude5", cwd, id, cwd)
	if err := os.RemoveAll(filepath.Join(home, ".claude5")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude5"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := states(t); got[id[:8]] != "stale" {
		t.Errorf("states %v, want stale", got)
	}
	if _, err := printMain(t, "--resume", id); err != nil {
		t.Errorf("resume of a session whose folder is now a file: %v", err)
	}
}

func TestARefusedLabelLaunchKeepsTheWinnersProjects(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	owner := task.LabelOwner(cwd, "r")
	for _, name := range []string{"s1", "s2"} {
		if _, err := s.ReserveProject(name, filepath.Join(t.TempDir(), name)); err != nil {
			t.Fatal(err)
		}
		if err := s.CommitProject(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetMainProjects(owner, []string{"s1"}); err != nil {
		t.Fatal(err)
	}
	liveRecord(t, s, owner)
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HRK_TEST_NEWS_COMMAND", "main")
	if exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMainNewsHookProcess$", "--", "--exec", "--name", "r", "--project", "s2").Run() == nil {
		t.Fatal("a second launch of a running label succeeded")
	}
	if got := s.MainProjects(owner); !slices.Equal(got, []string{"s1"}) {
		t.Errorf("the refused launch changed the projects to %v", got)
	}
}

func TestMainListFailsOnAnUnreadableRegistry(t *testing.T) {
	s := mainLaunchEnv(t)
	if err := os.Mkdir(filepath.Join(s.Dir(), "main-sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := printMain(t, "list"); err == nil {
		t.Error("a registry that cannot be read listed nothing and succeeded")
	}
}

// The label is claimed before the projects change: a launch whose project
// cannot be attached has already recorded its process.
func TestALabelIsClaimedBeforeTheProjectsChange(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	owner := task.LabelOwner(cwd, "r")
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HRK_TEST_NEWS_COMMAND", "main")
	if exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMainNewsHookProcess$", "--", "--exec", "--name", "r", "--project", "no-such-project").Run() == nil {
		t.Fatal("a launch with an unknown project succeeded")
	}
	if _, ok, err := s.ReadMainLive(owner); err != nil || !ok {
		t.Errorf("the label was not claimed before the projects were attached (%v)", err)
	}
}

func TestMainListPrintsARegistryErrorOnce(t *testing.T) {
	s := mainLaunchEnv(t)
	if err := os.Mkdir(filepath.Join(s.Dir(), "main-sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	cmd := newMainCommand()
	cmd.SetArgs([]string{"list"})
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&stderr)
	cmd.SilenceErrors = true
	if err := cmd.Execute(); err == nil || strings.Contains(stderr.String(), err.Error()) {
		t.Errorf("error %v, stderr %q: want the error returned once", err, stderr.String())
	}
}
