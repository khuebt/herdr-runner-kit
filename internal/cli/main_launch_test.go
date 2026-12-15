package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/khuebt/herdr-runner-kit/internal/harness"
	"github.com/khuebt/herdr-runner-kit/internal/herdr"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
	"github.com/khuebt/herdr-runner-kit/internal/wait"
)

func mainLaunchEnv(t *testing.T) *state.Store {
	t.Helper()
	root := filepath.Join(t.TempDir(), "main space's")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	for key, value := range map[string]string{
		"HRK_STATE_DIR": filepath.Join(root, "state"), "XDG_CONFIG_HOME": filepath.Join(root, "config"),
		"HOME": root, "HRK_TASK": "", "HRK_MAIN": "", runner.MainOwnerEnv: "", runner.MainSessionIDEnv: "", mainNewsHarnessEnv: "", "HERDR_PANE_ID": "", "HRK_TELEGRAM": "off",
		"CLAUDE_CONFIG_DIR": filepath.Join(root, "absent-claude"), "CLAUDE_CODE_SESSION_ID": "inherited-claude",
	} {
		t.Setenv(key, value)
	}
	s, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func printMain(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	cmd := newMainCommand()
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&strings.Builder{})
	err := cmd.Execute()
	return out.String(), err
}

func TestClaudeMainLaunchIdentity(t *testing.T) {
	mainLaunchEnv(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	claude := `#!/bin/sh
test "$HRK_MAIN" = "$$" && test -n "$HRK_MAIN_OWNER" && test "$HRK_MAIN_HARNESS" = claude || exit 1
while [ $# -gt 1 ]; do
  case "$1" in
    --session-id|--resume) test "$2" = "$HRK_MAIN_SESSION_ID" || exit 1; printf '%s\n' "$2"; exit 0 ;;
  esac
  shift
done
exit 1
`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(claude), 0o700); err != nil {
		t.Fatal(err)
	}
	const id = "3e0ab2cc-bece-42d3-bfb5-96161bb56ee1"
	for _, tc := range []struct {
		name    string
		args    []string
		printed bool
	}{
		{name: "printed", printed: true},
		{name: "exec", args: []string{"--exec"}},
		{name: "resume", args: []string{"--exec", "--resume", id}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cmd *exec.Cmd
			if tc.printed {
				out, err := printMain(t, tc.args...)
				if err != nil {
					t.Fatal(err)
				}
				cmd = exec.CommandContext(t.Context(), "sh", "-c", out)
			} else {
				t.Setenv("HRK_TEST_NEWS_COMMAND", "main")
				args := append([]string{"-test.run=^TestMainNewsHookProcess$", "--"}, tc.args...)
				cmd = exec.CommandContext(t.Context(), os.Args[0], args...)
			}
			out, err := cmd.Output()
			got := strings.TrimSpace(string(out))
			if err != nil || !claudeSessionUUID.MatchString(got) || tc.name == "resume" && got != id {
				t.Fatalf("Claude did not receive the launch identity: %q (%v)", out, err)
			}
		})
	}
}

func TestMainExtensionPrint(t *testing.T) {
	for _, agent := range []string{"pi", "omp", "pi:ollama/qwen3:8b:high", "omp:provider/model:auto"} {
		t.Run(agent, func(t *testing.T) {
			s := mainLaunchEnv(t)
			t.Setenv("TELEGRAM_BOT_TOKEN", "test-token-must-not-be-printed")
			out, err := printMain(t, "--agent", agent)
			if err != nil {
				t.Fatal(err)
			}
			spec, _ := harness.ParseMainSpec(agent)
			for _, want := range []string{"HRK_MAIN=1 HRK_MAIN_OWNER=", "HRK_MAIN_HARNESS=" + string(spec.Harness), "HRK_MAIN_NONCE=", "HRK_MAIN_INTERACTIVE=1", "hrk-main.ts", "--append-system-prompt", "SKILL.md", "main-transcripts", "unset CLAUDE_CODE_SESSION_ID"} {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in %s", want, out)
				}
			}
			for _, bad := range []string{"test-token-must-not-be-printed", "--yolo", "--dangerously", "omp-runner.yml", "--channels", "--settings"} {
				if strings.Contains(out, bad) {
					t.Errorf("unexpected %q", bad)
				}
			}
			if _, err := os.Stat(os.Getenv("CLAUDE_CONFIG_DIR")); !os.IsNotExist(err) {
				t.Fatalf("Claude setup touched: %v", err)
			}
			files, err := filepath.Glob(filepath.Join(s.Dir(), "main-transcripts", "*.jsonl"))
			if err != nil || len(files) != 1 {
				t.Fatalf("files %v: %v", files, err)
			}
			info, err := os.Stat(files[0])
			if err != nil || info.Size() != 0 || info.Mode().Perm() != 0o600 {
				t.Fatalf("bootstrap file: %v %v", info, err)
			}
			sessions, err := s.TypedMainSessions()
			if err != nil || len(sessions) != 0 {
				t.Fatalf("CLI registered before runtime header: %v %v", sessions, err)
			}
			assets, _ := filepath.Glob(filepath.Join(s.Dir(), "main-runtime", "*", "hrk-main.ts"))
			if len(assets) != 1 {
				t.Fatalf("assets: %v", assets)
			}
			for _, name := range []string{"hrk-main.ts", "SKILL.md", "references/commands.md"} {
				if _, err := os.Stat(filepath.Join(filepath.Dir(assets[0]), name)); err != nil {
					t.Fatal(err)
				}
			}
			// Parse through a real shell. Replace only the TTY check/exec script with an
			// argv dumper, leaving all emitted argument and environment quoting intact.
			capture := filepath.Join(t.TempDir(), "capture")
			if err := os.WriteFile(capture, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			shell := strings.Replace(out, harness.ShellQuote(mainInteractiveShell), harness.ShellQuote(`exec "$@"`), 1)
			prefix := " " + harness.ShellQuote(files[0]) + " "
			shell = strings.Replace(shell, prefix+string(spec.Harness)+" ", prefix+harness.ShellQuote(capture)+" ", 1)
			got, err := exec.Command("sh", "-c", shell).Output()
			if err != nil {
				t.Fatal(err)
			}
			argv := strings.Split(strings.TrimSuffix(string(got), "\n"), "\n")
			want := harness.MainArgs(spec, assets[0], filepath.Join(filepath.Dir(assets[0]), "SKILL.md"), files[0])[1:]
			if !slices.Equal(argv, want) {
				t.Fatalf("argv = %q, want %q", argv, want)
			}
		})
	}
}

func TestMainReserveTranscript(t *testing.T) {
	dir := t.TempDir()
	path, cleanup, err := reserveMainTranscript(dir, "collision")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := reserveMainTranscript(dir, "collision"); err == nil {
		t.Fatal("adopted existing empty file")
	}
	cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("empty failed launch retained: %v", err)
	}
	path, cleanup, err = reserveMainTranscript(dir, "written")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("runtime-owned"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanup()
	if data, err := os.ReadFile(path); err != nil || string(data) != "runtime-owned" {
		t.Fatalf("deleted runtime output: %q %v", data, err)
	}
}

func registeredMain(t *testing.T, s *state.Store, h task.Harness, id, owner, cwd string, at time.Time) state.MainSession {
	t.Helper()
	file := filepath.Join(t.TempDir(), "session file's.jsonl")
	header, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": id, "cwd": cwd})
	if err := os.WriteFile(file, append(header, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	m := state.MainSession{Harness: h, ID: id, Owner: owner, Cwd: cwd, Transcript: file, UpdatedAt: at}
	if err := s.RecordTypedMainSession(m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMainResumeSelection(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	now := time.Now()
	older := registeredMain(t, s, task.Pi, "shared", cwd, cwd, now.Add(-time.Minute))
	newer := registeredMain(t, s, task.Pi, "new", cwd, cwd, now)
	_ = registeredMain(t, s, task.Omp, "shared", cwd, cwd, now.Add(time.Minute))
	_ = registeredMain(t, s, task.Pi, "wrong-owner", t.TempDir(), cwd, now.Add(2*time.Minute))
	_ = registeredMain(t, s, task.Pi, "wrong-cwd", cwd, t.TempDir(), now.Add(3*time.Minute))
	for _, tc := range []struct {
		name string
		args []string
		pane herdr.PaneSession
		want string
	}{
		{name: "newest", want: newer.Transcript},
		{name: "explicit id", args: []string{older.ID}, want: older.Transcript},
		{name: "explicit path", args: []string{older.Transcript}, want: older.Transcript},
		{name: "explicit precedes pane", args: []string{newer.ID}, pane: herdr.PaneSession{Agent: "pi", Kind: "id", Value: older.ID}, want: newer.Transcript},
		{name: "pane id", pane: herdr.PaneSession{Agent: "pi", Kind: "id", Value: older.ID}, want: older.Transcript},
		{name: "pane path", pane: herdr.PaneSession{Agent: "pi", Kind: "path", Value: older.Transcript}, want: older.Transcript},
		{name: "wrong harness pane", pane: herdr.PaneSession{Agent: "omp", Kind: "id", Value: older.ID}, want: newer.Transcript},
		{name: "stale pane", pane: herdr.PaneSession{Agent: "pi", Kind: "id", Value: "gone"}, want: newer.Transcript},
		{name: "id cannot be path", pane: herdr.PaneSession{Agent: "pi", Kind: "id", Value: older.Transcript}, want: newer.Transcript},
		{name: "path cannot be id", pane: herdr.PaneSession{Agent: "pi", Kind: "path", Value: older.ID}, want: newer.Transcript},
		{name: "wrong owner", args: []string{"wrong-owner"}},
		{name: "wrong cwd", args: []string{"wrong-cwd"}},
		{name: "missing id", args: []string{"missing"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveMainResume(s, task.Pi, cwd, false, cwd, tc.args, tc.pane)
			if tc.want == "" {
				if err == nil {
					t.Fatalf("accepted %q", got)
				}
			} else if err != nil || got.Transcript != tc.want {
				t.Fatalf("%q %v, want %q", got.Transcript, err, tc.want)
			}
		})
	}
	// A plausible external header never makes an unregistered file resumable.
	external := filepath.Join(t.TempDir(), "external.jsonl")
	data, _ := os.ReadFile(older.Transcript)
	if err := os.WriteFile(external, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveMainResume(s, task.Pi, cwd, false, cwd, []string{external}, herdr.PaneSession{}); err == nil {
		t.Fatal("adopted external file")
	}
	if err := os.Remove(newer.Transcript); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveMainResume(s, task.Pi, cwd, false, cwd, nil, herdr.PaneSession{}); err == nil {
		t.Fatal("resumed missing newest file")
	}
	if _, err := os.Stat(newer.Transcript); !os.IsNotExist(err) {
		t.Fatal("recreated missing file")
	}
	if err := os.WriteFile(older.Transcript, []byte(`{"type":"session","version":3,"id":"wrong","cwd":"/wrong"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveMainResume(s, task.Pi, cwd, false, cwd, []string{older.ID}, herdr.PaneSession{}); err == nil {
		t.Fatal("accepted mismatching header")
	}
}

func TestMainResumeRebuildsAssetsAndKeepsOwner(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	owner := t.TempDir()
	t.Setenv(runner.MainOwnerEnv, owner)
	t.Setenv("HRK_MAIN", strconv.Itoa(os.Getpid()))
	t.Setenv(mainNewsHarnessEnv, "omp")
	if err := s.RecordMainTranscript("inherited-claude", "", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	m := registeredMain(t, s, task.Omp, "main", owner, cwd, time.Now())
	if _, err := s.ReserveProject("demo", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitProject("demo"); err != nil {
		t.Fatal(err)
	}
	out, err := printMain(t, "--agent", "omp:provider/model:high", "--resume", m.ID, "--project", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "HRK_MAIN_OWNER="+harness.ShellQuote(owner)) || !strings.Contains(out, "--resume "+harness.ShellQuote(m.Transcript)) || !strings.Contains(out, "--thinking high") {
		t.Fatalf("wrong resume: %s", out)
	}
	files, _ := filepath.Glob(filepath.Join(s.Dir(), "main-transcripts", "*"))
	if len(files) != 0 {
		t.Fatal("allocated file on resume")
	}
	assets, _ := filepath.Glob(filepath.Join(s.Dir(), "main-runtime", "*", "hrk-main.ts"))
	if len(assets) != 1 {
		t.Fatal("missing assets")
	}
	if err := os.Remove(assets[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := printMain(t, "--agent", "omp", "--resume", m.Transcript); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.MainProjects(owner), []string{"demo"}) || len(s.MainProjects(cwd)) != 0 {
		t.Fatal("resume lost attachments or attached them to the shell cwd")
	}
	if _, err := os.Stat(assets[0]); err != nil {
		t.Fatal("resume did not restore asset", err)
	}
	if got, _ := runner.MainOwner(s, func(key string) string {
		if key == "CLAUDE_CODE_SESSION_ID" {
			return ""
		}
		return os.Getenv(key)
	}); got != owner {
		t.Fatalf("owner = %s", got)
	}
}

func TestMainRejectsInvalidSpecAndMissingBinary(t *testing.T) {
	mainLaunchEnv(t)
	for _, agent := range []string{"codex", "pi::high", "omp::high", "pi:model:auto", "unknown"} {
		if _, err := printMain(t, "--agent", agent); err == nil {
			t.Fatalf("accepted %s", agent)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := printMain(t, "--agent", "pi", "--exec"); err == nil || !strings.Contains(err.Error(), "pi is not on PATH") {
		t.Fatalf("missing binary: %v", err)
	}
}

func TestMainRejectsNonTTY(t *testing.T) {
	mainLaunchEnv(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "pi"), []byte("#!/bin/sh\nexit 99\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	cmd := exec.CommandContext(context.Background(), "sh", "-c", "test -t 0 && test -t 1")
	cmd.Stdin, cmd.Stdout = os.Stdin, os.Stdout
	if cmd.Run() == nil {
		t.Skip("test process has a terminal")
	}
	if _, err := printMain(t, "--agent", "pi", "--exec"); err == nil || !strings.Contains(err.Error(), "interactive terminal") {
		t.Fatalf("non-TTY: %v", err)
	}
}

func TestMainLaunchKeepsLegacyRegisteredOwner(t *testing.T) {
	s := mainLaunchEnv(t)
	owner := t.TempDir()
	if err := s.RecordMainTranscript("inherited-claude", "", owner); err != nil {
		t.Fatal(err)
	}
	out, err := printMain(t, "--agent", "pi")
	if err != nil || !strings.Contains(out, "HRK_MAIN_OWNER="+harness.ShellQuote(owner)) {
		t.Fatalf("legacy owner lost: %s %v", out, err)
	}
}

func TestMainResumeRelativeFileAndAmbiguity(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	m := registeredMain(t, s, task.Pi, "id", cwd, cwd, time.Now())
	relative := "session.jsonl"
	file := filepath.Join(cwd, relative)
	data, err := os.ReadFile(m.Transcript)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	m.Transcript = file
	if err := s.RecordTypedMainSession(m); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveMainResume(s, task.Pi, cwd, false, cwd, []string{relative}, herdr.PaneSession{}); err != nil || got.Transcript != file {
		t.Fatalf("relative file: %q %v", got.Transcript, err)
	}
	_ = registeredMain(t, s, task.Pi, relative, cwd, cwd, time.Now())
	if _, err := resolveMainResume(s, task.Pi, cwd, false, cwd, []string{relative}, herdr.PaneSession{}); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("ambiguous ref: %v", err)
	}
	if _, err := resolveMainResume(s, task.Pi, cwd, false, cwd, []string{""}, herdr.PaneSession{}); err == nil {
		t.Fatal("empty explicit ref selected newest")
	}
	if err := os.WriteFile(filepath.Join(s.Dir(), "main-sessions.json"), []byte(`{"version":999}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveMainResume(s, task.Pi, cwd, false, cwd, []string{file}, herdr.PaneSession{}); err == nil {
		t.Fatal("ignored corrupt registry")
	}
}

func TestMainPrintedFailureCleansOnlyNewEmptyTranscript(t *testing.T) {
	s := mainLaunchEnv(t)
	out, err := printMain(t, "--agent", "pi")
	if err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("sh", "-c", out).Run(); err == nil {
		t.Fatal("printed non-TTY launch succeeded")
	}
	files, _ := filepath.Glob(filepath.Join(s.Dir(), "main-transcripts", "*.jsonl"))
	if len(files) != 0 {
		t.Fatal("failed printed launch kept empty reservation")
	}
	cwd, _ := os.Getwd()
	m := registeredMain(t, s, task.Pi, "resume", cwd, cwd, time.Now())
	out, err = printMain(t, "--agent", "pi", "--resume", m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("sh", "-c", out).Run(); err == nil {
		t.Fatal("printed non-TTY resume succeeded")
	}
	if _, err := os.Stat(m.Transcript); err != nil {
		t.Fatal("failed resume removed existing transcript", err)
	}
}

func TestMainNameLabelsTheOwner(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	if _, err := s.ReserveProject("demo", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitProject("demo"); err != nil {
		t.Fatal(err)
	}
	labelled := task.LabelOwner(cwd, "review")
	for _, agent := range []string{"claude", "pi"} {
		out, err := printMain(t, "--agent", agent, "--name", "review", "--project", "demo")
		if err != nil || !strings.Contains(out, runner.MainOwnerEnv+"="+harness.ShellQuote(labelled)) {
			t.Fatalf("%s: %s %v", agent, out, err)
		}
	}
	if !slices.Equal(s.MainProjects(labelled), []string{"demo"}) || len(s.MainProjects(cwd)) != 0 {
		t.Fatal("--project attached to another owner than the labelled main")
	}
	for _, bad := range []string{"Review", "-x", "a/b", "a#b", strings.Repeat("a", 33)} {
		if _, err := printMain(t, "--name", bad); err == nil || !strings.Contains(err.Error(), "--name") {
			t.Errorf("--name %q: %v", bad, err)
		}
	}
	// Without --name nothing changes.
	if out, err := printMain(t, "--agent", "claude"); err != nil || !strings.Contains(out, runner.MainOwnerEnv+"="+harness.ShellQuote(cwd)+" ") {
		t.Fatalf("unlabelled: %s %v", out, err)
	}
}

func TestMainResumeKeepsTheLabel(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	a, b := task.LabelOwner(cwd, "a"), task.LabelOwner(cwd, "b")
	exports := func(out, owner string) bool {
		return strings.Contains(out, runner.MainOwnerEnv+"="+harness.ShellQuote(owner)+" ")
	}

	// Claude: the recorded owner is exported, so --name need not be retyped.
	const id = "3e0ab2cc-bece-42d3-bfb5-96161bb56ee1"
	if err := s.RecordMainTranscript(id, "", a); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--resume", id}, {"--resume", id, "--name", "a"}} {
		if out, err := printMain(t, args...); err != nil || !exports(out, a) {
			t.Fatalf("%q: %s %v", args, out, err)
		}
	}
	if _, err := printMain(t, "--resume", id, "--name", "b"); err == nil || !strings.Contains(err.Error(), "owner cannot change") {
		t.Fatalf("a contradicting --name: %v", err)
	}

	// pi: without --name every label of the root is eligible.
	ma := registeredMain(t, s, task.Pi, "pi-a", a, cwd, time.Now())
	if out, err := printMain(t, "--agent", "pi", "--resume"); err != nil || !exports(out, a) {
		t.Fatalf("pi resume without --name: %s %v", out, err)
	}
	mb := registeredMain(t, s, task.Pi, "pi-b", b, cwd, time.Now().Add(time.Minute))
	_ = registeredMain(t, s, task.Pi, "pi-plain", cwd, cwd, time.Now().Add(2*time.Minute))
	if _, err := resolveMainResume(s, task.Pi, cwd, false, cwd, nil, herdr.PaneSession{}); err == nil || !strings.Contains(err.Error(), "(none), a, b") {
		t.Fatalf("ambiguous labels: %v", err)
	}
	if got, err := resolveMainResume(s, task.Pi, cwd, false, cwd, []string{ma.ID}, herdr.PaneSession{}); err != nil || got.Owner != a {
		t.Fatalf("by id: %+v %v", got, err)
	}
	// A pane that names a's session picks it, and --name b contradicts it.
	if _, err := resolveMainResume(s, task.Pi, b, true, cwd, nil, herdr.PaneSession{Agent: "pi", Kind: "id", Value: ma.ID}); err == nil || !strings.Contains(err.Error(), "owner cannot change") {
		t.Fatalf("pane of a with --name b: %v", err)
	}
	if got, err := resolveMainResume(s, task.Pi, cwd, false, cwd, nil, herdr.PaneSession{Agent: "pi", Kind: "id", Value: ma.ID}); err != nil || got.Owner != a {
		t.Fatalf("pane of a without --name: %+v %v", got, err)
	}
	if got, err := resolveMainResume(s, task.Pi, a, true, cwd, nil, herdr.PaneSession{}); err != nil || got.Owner != a {
		t.Fatalf("--name a: %+v %v", got, err)
	}
	if _, err := resolveMainResume(s, task.Pi, a, true, cwd, []string{mb.ID}, herdr.PaneSession{}); err == nil {
		t.Fatal("--name a resumed b's session")
	}
	if out, err := printMain(t, "--agent", "pi", "--resume", "--name", "b"); err != nil || !exports(out, b) {
		t.Fatalf("pi resume --name b: %s %v", out, err)
	}
}

func TestMainRefusesALiveLabel(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	labelled := task.LabelOwner(cwd, "a")
	start, err := wait.ProcessStart(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	// A live main recorded by hrk main --exec.
	if err := s.RecordMainLive(labelled, state.MainLive{PID: os.Getpid(), ProcessStart: start}); err != nil {
		t.Fatal(err)
	}
	for _, agent := range []string{"claude", "pi"} {
		if _, err := printMain(t, "--agent", agent, "--name", "a"); err == nil || !strings.Contains(err.Error(), "pick another --name") {
			t.Fatalf("%s: a live label was not refused: %v", agent, err)
		}
	}
	if _, err := printMain(t, "--agent", "claude", "--name", "b"); err != nil {
		t.Fatalf("another label: %v", err)
	}
	// A stale record, of a reused PID or a gone process, is ignored.
	for _, stale := range []state.MainLive{{PID: os.Getpid(), ProcessStart: start + "-earlier"}, {PID: 1 << 30, ProcessStart: start}} {
		if err := s.RecordMainLive(labelled, stale); err != nil {
			t.Fatal(err)
		}
		if _, err := printMain(t, "--agent", "claude", "--name", "a"); err != nil {
			t.Fatalf("stale record %+v: %v", stale, err)
		}
	}
	// A pi or omp main between deliveries shows by its lease.
	if err := s.SaveMainNews(state.MainNews{
		Version: state.MainNewsVersion, Owner: labelled, Cursor: state.CursorName(labelled), Generation: 1, ActiveSince: time.Now(),
		Lease: &state.MainNewsLease{PID: os.Getpid(), ProcessStart: start, Nonce: "n"}, Log: state.MainNewsLog{Digest: state.NewsDigest(nil)},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := printMain(t, "--agent", "pi", "--name", "a"); err == nil || !strings.Contains(err.Error(), "pick another --name") {
		t.Fatalf("a live lease was not refused: %v", err)
	}
	// The probe never takes the shared cursor lock, and unlabelled mains keep
	// today's behaviour.
	unlock, err := s.LockCursor(state.CursorName(labelled), "hook")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	_, _ = printMain(t, "--agent", "claude", "--name", "a")
	if data, _ := os.ReadFile(filepath.Join(s.Dir(), "cursor-"+state.CursorName(labelled)+".lock")); !strings.HasPrefix(string(data), "hook ") {
		t.Fatalf("the probe rewrote the cursor lock: %q", data)
	}
	if _, err := printMain(t, "--agent", "claude"); err != nil {
		t.Fatalf("unlabelled: %v", err)
	}
}

func TestMainExecRecordsALabelledMain(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\necho $$\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HRK_TEST_NEWS_COMMAND", "main")
	out, err := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMainNewsHookProcess$", "--", "--exec", "--name", "a").Output()
	if err != nil {
		t.Fatal(err)
	}
	live, ok, err := s.ReadMainLive(task.LabelOwner(cwd, "a"))
	if err != nil || !ok || strconv.Itoa(live.PID) != strings.TrimSpace(string(out)) {
		t.Fatalf("record %+v, %v; want the exec'd main's pid %s", live, ok, out)
	}
	// That main has exited, so the label is free again.
	if _, err := printMain(t, "--name", "a"); err != nil {
		t.Fatalf("a label of an exited main: %v", err)
	}
}

func TestLabelledMainStartsTelegramOnlyWhenAsked(t *testing.T) {
	mainLaunchEnv(t)
	for _, tc := range []struct {
		args    []string
		channel bool
	}{
		{[]string{"--agent", "claude"}, true},
		{[]string{"--name", "a"}, false},
		{[]string{"--name", "a", "--telegram"}, true},
	} {
		out, err := printMain(t, tc.args...)
		if err != nil || strings.Contains(out, "--channels") != tc.channel || strings.Contains(out, "--settings") != tc.channel {
			t.Errorf("%q: channel %v in %s (%v)", tc.args, tc.channel, out, err)
		}
	}
	if _, err := printMain(t, "--agent", "pi", "--telegram"); err == nil {
		t.Error("--telegram accepted for a pi main")
	}
}

func TestClaudeResumeByNamePicksThatLabelsSession(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	folder := filepath.Join("/h/.claude/projects", strings.Map(func(r rune) rune {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return r
		}
		return '-'
	}, cwd))
	const review, plain = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	if err := s.RecordMainTranscript(review, filepath.Join(folder, review+".jsonl"), task.LabelOwner(cwd, "review")); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMainTranscript(plain, filepath.Join(folder, plain+".jsonl"), cwd); err != nil {
		t.Fatal(err)
	}
	out, err := printMain(t, "--resume", "--name", "review")
	if err != nil || !strings.HasSuffix(out, " --resume "+review+"\n") {
		t.Fatalf("--resume --name review: %s %v", out, err)
	}
	if _, err := printMain(t, "--resume"); err == nil || !strings.Contains(err.Error(), "(none), review") {
		t.Fatalf("--resume among several labels: %v", err)
	}
	if _, err := printMain(t, "--resume", "--name", "other"); err == nil || !strings.Contains(err.Error(), "no main session") {
		t.Fatalf("--resume --name of no session: %v", err)
	}
}

func TestMainLabelClaimIsSerialised(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	labelled := task.LabelOwner(cwd, "a")
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Another launch holds the claim lock: this one waits for it, then sees
	// the main that launch recorded and is refused.
	unlock, err := s.LockMainLive(labelled)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HRK_TEST_NEWS_COMMAND", "main")
	launch := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMainNewsHookProcess$", "--", "--exec", "--name", "a")
	var out strings.Builder
	launch.Stdout, launch.Stderr = &out, &out
	if err := launch.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- launch.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("the launch did not wait for the claim lock: %v %s", err, out.String())
	case <-time.After(300 * time.Millisecond):
	}
	start, err := wait.ProcessStart(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMainLive(labelled, state.MainLive{PID: os.Getpid(), ProcessStart: start}); err != nil {
		t.Fatal(err)
	}
	unlock()
	if err := <-done; err == nil || !strings.Contains(out.String(), "pick another --name") {
		t.Fatalf("the second launch was not refused: %v %s", err, out.String())
	}
	// A record that cannot be read refuses rather than lets a launch through.
	path := filepath.Join(s.Dir(), "main-live-"+state.CursorName(labelled)+".json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := printMain(t, "--name", "a"); err == nil || !strings.Contains(err.Error(), "running main") {
		t.Fatalf("an unreadable record: %v", err)
	}
}

func TestMainNameBesideAFolderNamedLikeALabel(t *testing.T) {
	mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	// A folder named like the old root#label form is no label of anything.
	if err := os.Mkdir(cwd+"#b", 0o700); err != nil {
		t.Fatal(err)
	}
	for _, agent := range []string{"claude", "pi"} {
		out, err := printMain(t, "--agent", agent, "--name", "b")
		if err != nil || !strings.Contains(out, runner.MainOwnerEnv+"="+harness.ShellQuote(task.LabelOwner(cwd, "b"))+" ") {
			t.Errorf("%s --name b beside %s#b: %s %v", agent, cwd, out, err)
		}
	}
	if _, err := printMain(t, "--name", ""); err == nil || !strings.Contains(err.Error(), "--name") {
		t.Errorf("an empty --name: %v", err)
	}
}

func TestAttachedProjectNewsReachesTheFirstWait(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	if _, err := s.ReserveProject("demo", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitProject("demo"); err != nil {
		t.Fatal(err)
	}
	r := testRunner(t)
	r.Store = s
	proj := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: "demo work", Owner: task.ProjectOwner("demo"), Gate: task.GateAuto, Status: task.Running}
	proj.Herdr.PaneID = "w1:p1"
	if err := s.Create(proj); err != nil {
		t.Fatal(err)
	}
	if _, err := printMain(t, "--name", "watch", "--project", "demo"); err != nil {
		t.Fatal(err)
	}
	// The project task finishes before the new main's first wait.
	if _, err := r.Report(proj.ID, runner.ReportOptions{Status: task.Done, Summary: "finished"}); err != nil {
		t.Fatal(err)
	}
	res, err := wait.Run(context.Background(), r, wait.Options{Owner: task.LabelOwner(cwd, "watch"), Window: time.Millisecond, Timeout: 2 * time.Second})
	if err != nil || len(res.Lines) != 1 || !strings.HasPrefix(res.Lines[0], proj.ID+" done") {
		t.Fatalf("first wait: %+v %v", res, err)
	}
}

func TestMainRefusesARegistryItCannotRead(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	id := "0b7e4a52-6f43-4c39-9a37-2d0f1e8c5a11"
	if err := s.RecordMainTranscript(id, "", task.LabelOwner(cwd, "a")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.Dir(), "main-sessions")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	// Neither a resume, which would lose the label, nor a launch, which
	// could not register, goes ahead.
	for _, args := range [][]string{{"--resume", id}, {"--name", "a"}, {"--resume", "--name", "a"}} {
		if _, err := printMain(t, args...); err == nil || !strings.Contains(err.Error(), "registered main sessions") {
			t.Errorf("main %v with an unreadable registry: %v", args, err)
		}
	}
}

// A folder created after a label was claimed, named as the label once was,
// is an ordinary folder: its main, spawns and waits stay apart from the
// label's, and the label's open wait never sees its news.
func TestAFolderCreatedAfterALabelStaysApart(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	labelled := task.LabelOwner(cwd, "late")
	id := "5d1c2b7a-3e4f-4a5b-8c6d-7e8f9a0b1c2d"
	if err := s.RecordMainTranscript(id, "", labelled); err != nil {
		t.Fatal(err)
	}
	start, err := wait.ProcessStart(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMainLive(labelled, state.MainLive{PID: os.Getpid(), ProcessStart: start}); err != nil {
		t.Fatal(err)
	}
	r := testRunner(t)
	r.Store = s
	running := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: "label work", Owner: labelled, Gate: task.GateAuto, Status: task.Running}
	if err := s.Create(running); err != nil {
		t.Fatal(err)
	}
	type result struct {
		res wait.Result
		err error
	}
	open := make(chan result, 1)
	go func() {
		res, err := wait.Run(context.Background(), r, wait.Options{Owner: labelled, Window: time.Millisecond, Timeout: 1500 * time.Millisecond})
		open <- result{res, err}
	}()
	time.Sleep(200 * time.Millisecond)
	sibling := cwd + "#late"
	if err := os.Mkdir(sibling, 0o700); err != nil {
		t.Fatal(err)
	}
	other := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: "sibling work", Owner: runner.CallerOwner(context.Background(), sibling), Gate: task.GateAuto, Status: task.Running}
	other.Herdr.PaneID = "w1:p9"
	if err := s.Create(other); err != nil {
		t.Fatal(err)
	}
	if other.Owner != sibling {
		t.Fatalf("the sibling's owner = %q", other.Owner)
	}
	// spawn gives a new owner its cursor before the task's first event.
	if err := s.InitCursor(state.CursorName(sibling)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Report(other.ID, runner.ReportOptions{Status: task.Done, Summary: "finished"}); err != nil {
		t.Fatal(err)
	}
	if got := <-open; got.err != nil || len(got.res.Lines) != 0 {
		t.Fatalf("the label's open wait: %+v %v", got.res, got.err)
	}
	res, err := wait.Run(context.Background(), r, wait.Options{Owner: sibling, Window: time.Millisecond, Timeout: time.Second})
	if err != nil || len(res.Lines) != 1 || !strings.HasPrefix(res.Lines[0], other.ID+" done") {
		t.Fatalf("the sibling's wait: %+v %v", res, err)
	}
	// Once its main has ended, the label's resume keeps its owner and starts
	// no Telegram channel.
	if err := os.Remove(filepath.Join(s.Dir(), "main-live-"+state.CursorName(labelled)+".json")); err != nil {
		t.Fatal(err)
	}
	out, err := printMain(t, "--resume", id)
	if err != nil || !strings.Contains(out, runner.MainOwnerEnv+"="+harness.ShellQuote(labelled)+" ") || strings.Contains(out, "--channels") {
		t.Errorf("a resume of the label: %s %v", out, err)
	}
	t.Chdir(sibling)
	if out, err := printMain(t, "--agent", "claude"); err != nil || !strings.Contains(out, runner.MainOwnerEnv+"="+harness.ShellQuote(sibling)+" ") {
		t.Errorf("a main of the sibling: %s %v", out, err)
	}
}

// A pane whose own session is known is resumed, or refused, but never
// swapped for the folder's other sessions.
func TestMainPaneSessionIsNeverSwapped(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	c, d := task.LabelOwner(cwd, "c"), task.LabelOwner(cwd, "d")
	for _, h := range []task.Harness{task.Pi, task.Omp} {
		mc := registeredMain(t, s, h, string(h)+"-c", c, cwd, time.Now())
		_ = registeredMain(t, s, h, string(h)+"-d", d, cwd, time.Now().Add(time.Minute))
		if err := os.MkdirAll(cwd+"#c", 0o700); err != nil {
			t.Fatal(err)
		}
		for _, pane := range []herdr.PaneSession{{Agent: string(h), Kind: "id", Value: mc.ID}, {Agent: string(h), Kind: "path", Value: mc.Transcript}} {
			if got, err := resolveMainResume(s, h, cwd, false, cwd, nil, pane); err != nil || got.ID != mc.ID {
				t.Errorf("%s pane %s: %+v %v", h, pane.Kind, got, err)
			}
			if _, err := resolveMainResume(s, h, d, true, cwd, nil, pane); err == nil || !strings.Contains(err.Error(), "owner cannot change") {
				t.Errorf("%s pane %s with --name d: %v", h, pane.Kind, err)
			}
		}
		// A pane session registered under another root is refused, not
		// replaced by this root's newest session.
		moved := registeredMain(t, s, h, string(h)+"-moved", "/elsewhere", cwd, time.Now())
		if _, err := resolveMainResume(s, h, cwd, false, cwd, nil, herdr.PaneSession{Agent: string(h), Kind: "id", Value: moved.ID}); err == nil || !strings.Contains(err.Error(), "this pane's") {
			t.Errorf("%s pane of another root: %v", h, err)
		}
		// Nor is one started in another folder of the same repository.
		sub := filepath.Join(cwd, "sub")
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		inSub := registeredMain(t, s, h, string(h)+"-sub", task.LabelOwner(cwd, "c"), sub, time.Now())
		for _, pane := range []herdr.PaneSession{{Agent: string(h), Kind: "id", Value: inSub.ID}, {Agent: string(h), Kind: "path", Value: inSub.Transcript}} {
			if _, err := resolveMainResume(s, h, cwd, false, cwd, nil, pane); err == nil || !strings.Contains(err.Error(), "started in "+sub) || !strings.Contains(err.Error(), "hrk main --agent "+string(h)+" --resume") {
				t.Errorf("%s pane %s of a session started in %s: %v", h, pane.Kind, sub, err)
			}
		}
	}
}

// A real repository with # in its name is an unlabelled owner, from its
// own checkout and from a linked one outside it.
func TestARepositoryWithAHashInItsNameKeepsItsNews(t *testing.T) {
	s := mainLaunchEnv(t)
	repo := filepath.Join(t.TempDir(), "repo#app")
	linked := t.TempDir()
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	m := registeredMain(t, s, task.Pi, "pi-linked", repo, linked, time.Now())
	if got, err := resolveMainResume(s, task.Pi, repo, false, linked, nil, herdr.PaneSession{}); err != nil || got.ID != m.ID {
		t.Fatalf("resume from the linked checkout: %+v %v", got, err)
	}
	r := testRunner(t)
	r.Store = s
	if _, err := wait.Run(context.Background(), r, wait.Options{Owner: repo, Window: time.Millisecond, Timeout: time.Millisecond}); err != nil {
		t.Fatalf("wait in the main checkout: %v", err)
	}
}

// A launch that fails after its claim leaves no folder or label reserved.
func TestAFailedLaunchReservesNothing(t *testing.T) {
	mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HRK_TEST_NEWS_COMMAND", "main")
	launch := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMainNewsHookProcess$", "--", "--exec", "--name", "invalid", "--project", "missing")
	if out, err := launch.CombinedOutput(); err == nil {
		t.Fatalf("a launch with a missing project started: %s", out)
	}
	if _, err := printMain(t, "--name", "invalid"); err != nil {
		t.Errorf("the label after a failed launch: %v", err)
	}
	if err := os.Mkdir(cwd+"#invalid", 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd + "#invalid")
	if _, err := printMain(t, "--agent", "claude"); err != nil {
		t.Errorf("the folder named like the label: %v", err)
	}
}

func TestClaudeResumeIgnoresADamagedPiRegistry(t *testing.T) {
	s := mainLaunchEnv(t)
	cwd, _ := os.Getwd()
	if err := os.WriteFile(filepath.Join(s.Dir(), "main-sessions.json"), []byte("{trunc"), 0o600); err != nil {
		t.Fatal(err)
	}
	const id = "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"
	// Claude keeps a folder's transcripts in a folder named after it.
	project := regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(cwd, "-")
	if err := s.RecordMainTranscript(id, filepath.Join(t.TempDir(), project, id+".jsonl"), cwd); err != nil {
		t.Fatal(err)
	}
	got, err := resumeID(nil, func() string { return "" }, "")
	if err != nil || got != id {
		t.Fatalf("Claude resume beside a damaged pi registry: %q, %v", got, err)
	}
}
