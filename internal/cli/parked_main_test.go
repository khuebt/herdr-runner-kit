package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

const (
	parkedJobID     = "6331f796"
	parkedSessionID = "6331f796-b294-4673-8360-f85175ee56ac"
)

// writeClaudeSession writes one ~/.claude*/sessions/<pid>.json with only the
// fields the link reads.
func writeClaudeSession(t *testing.T, cfg string, pid int, fields map[string]string) {
	t.Helper()
	dir := filepath.Join(cfg, "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(pid)+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// exitedPID is the pid of a process that has exited, as the launch process of
// a main that Claude parked is once the original exits.
func exitedPID(t *testing.T) string {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return strconv.Itoa(cmd.Process.Pid)
}

// daemonStarterID is the main whose launch environment Claude's daemon, and
// so every background job it runs, inherited: the daemon is started by the
// first session that parks a job in a config folder.
const daemonStarterID = "12afa9d7-6d7f-4ad9-b57e-58aabf247132"

// parkedMainEnv sets up a main (promptMainID, owner) that Claude parked as the
// background job parkedSessionID. The main is listed, as hrk main --exec lists
// it before it starts Claude. The job carries the environment of the session
// that started Claude's daemon, a listed main of another folder whose launch
// process has exited, and not that of the main that was parked. It returns the
// store and the owner of the parked main.
func parkedMainEnv(t *testing.T) (*state.Store, string) {
	t.Helper()
	s := mainLaunchEnv(t)
	owner, starterOwner := t.TempDir(), t.TempDir()
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	t.Setenv("CLAUDE_JOB_DIR", filepath.Join(cfg, "jobs", parkedJobID))
	t.Setenv("HRK_MAIN", exitedPID(t))
	t.Setenv(runner.MainSessionIDEnv, daemonStarterID)
	t.Setenv(runner.MainOwnerEnv, starterOwner)
	t.Setenv(mainNewsHarnessEnv, "claude")
	t.Setenv("CLAUDE_CODE_SESSION_ID", parkedSessionID)
	for id, folder := range map[string]string{promptMainID: owner, daemonStarterID: starterOwner} {
		if err := recordMainLaunch(s, id, "", folder); err != nil {
			t.Fatal(err)
		}
	}
	writeClaudeSession(t, cfg, 100, map[string]string{"sessionId": promptMainID, "kind": "interactive", "parkedJobId": parkedJobID})
	writeClaudeSession(t, cfg, 200, map[string]string{"sessionId": parkedSessionID, "kind": "bg", "jobId": parkedJobID})
	return s, owner
}

func TestPromptNewsHookServesAParkedMain(t *testing.T) {
	s, owner := parkedMainEnv(t)
	promptNewsSeed(t, s, owner)
	out, reason := runPromptNews(t, parkedSessionID)
	if reason != "delivered" || !strings.Contains(out, " stopped") {
		t.Fatalf("parked job not served: reason %s, output %q", reason, out)
	}
	if got := s.MainSessionOwner(parkedSessionID); got != owner {
		t.Errorf("parked job registered with owner %q, want %q", got, owner)
	}
	if got, isMain := runner.MainOwner(s, os.Getenv); !isMain || got != owner {
		t.Errorf("MainOwner = %q, %t; want %q, true", got, isMain, owner)
	}
}

func TestStopHookServesAParkedMain(t *testing.T) {
	s, owner := parkedMainEnv(t)
	tk := &task.Task{Kind: "fix", Agent: "claude", Title: "scratch", Owner: owner, Status: task.Done, FinishedAt: time.Now()}
	if err := s.Create(tk); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCursor(state.CursorName(owner), 0); err != nil {
		t.Fatal(err)
	}
	appendNews(t, s, owner, tk.ID, "done", false)
	cmd := newAutoarmCommand()
	cmd.SetContext(t.Context())
	cmd.SetIn(strings.NewReader(`{"session_id":"` + parkedSessionID + `","cwd":"` + t.TempDir() + `"}`))
	if reason := runAutoarmHook(cmd); reason != "wake-requested" {
		t.Fatalf("Stop hook reason = %s, want wake-requested", reason)
	}
	if got := s.MainSessionOwner(parkedSessionID); got != owner {
		t.Errorf("parked job registered with owner %q, want %q", got, owner)
	}
}

func TestParkedMainLinkRefusesUnrelatedSessions(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, cfg string){
		"session no file knows": func(t *testing.T, _ string) {
			t.Setenv("CLAUDE_CODE_SESSION_ID", promptOtherID)
		},
		"job nobody parked": func(t *testing.T, cfg string) {
			writeClaudeSession(t, cfg, 100, map[string]string{"sessionId": promptMainID, "kind": "interactive", "parkedJobId": "deadbeef"})
		},
		"interactive session, not a job": func(t *testing.T, cfg string) {
			writeClaudeSession(t, cfg, 200, map[string]string{"sessionId": parkedSessionID, "kind": "interactive", "jobId": parkedJobID})
		},
		"original is no registered main": func(t *testing.T, cfg string) {
			writeClaudeSession(t, cfg, 100, map[string]string{"sessionId": promptOtherID, "kind": "interactive", "parkedJobId": parkedJobID})
		},
		"job folder of another job": func(t *testing.T, cfg string) {
			t.Setenv("CLAUDE_JOB_DIR", filepath.Join(cfg, "jobs", "deadbeef"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, owner := parkedMainEnv(t)
			change(t, os.Getenv("CLAUDE_CONFIG_DIR"))
			promptNewsSeed(t, s, owner)
			id := os.Getenv("CLAUDE_CODE_SESSION_ID")
			out, reason := runPromptNews(t, id)
			if out != "" || reason != "not-main" {
				t.Errorf("refused session: reason %s, output %q", reason, out)
			}
			if s.IsMainSession(id) {
				t.Error("refused session registered itself as a main")
			}
			if off, _, _ := s.Cursor(state.CursorName(owner)); off != 0 {
				t.Errorf("refused session moved the cursor to %d", off)
			}
		})
	}
}

func TestDoctorReportsAnUnregisteredSession(t *testing.T) {
	s := mainLaunchEnv(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", promptOtherID)
	res, inSession := checkMainSession(os.Getenv)
	if !inSession || res.level != "warn" || !strings.Contains(res.fix, "hrk main --exec --resume") {
		t.Fatalf("unregistered session: %+v, in session %t", res, inSession)
	}
	if err := s.RecordMainSession(promptOtherID); err != nil {
		t.Fatal(err)
	}
	if res, _ := checkMainSession(os.Getenv); res.level != "ok" {
		t.Errorf("registered main: %+v", res)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	if _, inSession := checkMainSession(os.Getenv); inSession {
		t.Error("reported a session outside Claude")
	}
}

// A parked job inherits HRK_MAIN, and wait used to read a session that is no
// main under HRK_MAIN as a stale child and return at once without a word.
func TestWaitInAParkedMainReturnsTheMainsNews(t *testing.T) {
	s, owner := parkedMainEnv(t)
	tk := &task.Task{Kind: "fix", Agent: "claude", Title: "scratch", Owner: owner, Status: task.Done, FinishedAt: time.Now()}
	if err := s.Create(tk); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCursor(state.CursorName(owner), 0); err != nil {
		t.Fatal(err)
	}
	appendNews(t, s, owner, tk.ID, "done", false)
	wait := func() string {
		t.Helper()
		var out strings.Builder
		cmd := newWaitCommand()
		cmd.SetArgs([]string{"--all-news", "--timeout=2s"})
		cmd.SetOut(&out)
		cmd.SetContext(t.Context())
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := wait(); !strings.Contains(got, "done "+tk.ID) {
		t.Fatalf("wait in the parked job printed %q, want the news of %s", got, tk.ID)
	}
	// An unrelated session under the same launch environment stays silent.
	t.Setenv("CLAUDE_CODE_SESSION_ID", promptOtherID)
	if got := wait(); got != "" {
		t.Errorf("wait in an unrelated session printed %q", got)
	}
}

func removeOriginalSession(t *testing.T) {
	t.Helper()
	if err := os.Remove(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "sessions", "100.json")); err != nil {
		t.Fatal(err)
	}
}

// The second main parked in a config folder: its job runs in a spare of the
// daemon the first main started, so the HRK_MAIN* variables name that first
// main. It is served as the main that was parked, with that main's owner.
func TestSecondMainParkedInTheSameDaemonIsServed(t *testing.T) {
	s, owner := parkedMainEnv(t)
	promptNewsSeed(t, s, owner)
	out, reason := runPromptNews(t, parkedSessionID)
	if reason != "delivered" || !strings.Contains(out, " stopped") {
		t.Fatalf("reason %s, output %q", reason, out)
	}
	if got := s.MainSessionOwner(parkedSessionID); got != owner {
		t.Errorf("job registered with owner %q, want %q", got, owner)
	}
	if got := s.MainSessionParkedFrom(parkedSessionID); got != promptMainID {
		t.Errorf("job linked to %q, want %q", got, promptMainID)
	}
	if got, isMain := runner.MainOwner(s, os.Getenv); !isMain || got != owner {
		t.Errorf("MainOwner = %q, %t; want %q, true", got, isMain, owner)
	}
}

// Claude removes the original's session file when its process exits; the job
// that was served stays the main.
func TestParkedMainStaysServedAfterTheOriginalExits(t *testing.T) {
	s, owner := parkedMainEnv(t)
	promptNewsSeed(t, s, owner)
	if _, reason := runPromptNews(t, parkedSessionID); reason != "delivered" {
		t.Fatalf("first turn: %s", reason)
	}
	removeOriginalSession(t)
	appendNews(t, s, owner, "t9999", "stopped", true)
	out, reason := runPromptNews(t, parkedSessionID)
	if reason != "delivered" || !strings.Contains(out, "stopped t9999") {
		t.Fatalf("after the original's file is gone: reason %s, output %q", reason, out)
	}
	if got, isMain := runner.MainOwner(s, os.Getenv); !isMain || got != owner {
		t.Errorf("MainOwner = %q, %t; want %q, true", got, isMain, owner)
	}
}

// A job whose original exited before any hook served it has nothing but the
// daemon's environment left, which names the daemon starter and would serve
// every other job of the daemon (a parked runner, a main of another folder)
// as that main. It stays unserved.
func TestUnrelatedJobOfTheSameDaemonIsRefused(t *testing.T) {
	s, owner := parkedMainEnv(t)
	removeOriginalSession(t)
	promptNewsSeed(t, s, owner)
	for _, id := range []string{parkedSessionID, "6331f796-0000-4000-8000-000000000001"} {
		t.Setenv("CLAUDE_CODE_SESSION_ID", id)
		if out, reason := runPromptNews(t, id); out != "" || reason != "not-main" {
			t.Errorf("%s: reason %s, output %q", id, reason, out)
		}
		if s.IsMainSession(id) {
			t.Errorf("%s registered itself as a main", id)
		}
	}
	if got, isMain := runner.MainOwner(s, os.Getenv); isMain || got != "" {
		t.Errorf("MainOwner = %q, %t; want no main", got, isMain)
	}
}

// A main parked before its first turn is already listed by its launch.
func TestMainLaunchListsTheSessionWithItsOwner(t *testing.T) {
	s := mainLaunchEnv(t)
	if err := recordMainLaunch(s, promptMainID, "", "/work/app"); err != nil {
		t.Fatal(err)
	}
	if !s.IsMainSession(promptMainID) || s.MainSessionOwner(promptMainID) != "/work/app" {
		t.Errorf("sessions = %+v", s.MainSessions())
	}
	if err := recordMainLaunch(s, "", "", "/work/app"); err != nil || len(s.MainSessions()) != 1 {
		t.Errorf("a launch without a session id listed %+v (%v)", s.MainSessions(), err)
	}
}

// The daemon exits when idle and is restarted by whichever session parks
// next. A runner can start it, and every spare then carries that runner's
// HRK_TASK and no HRK_MAIN*; a main parked into it is still that main.
func TestMainParkedIntoARunnersDaemonIsServed(t *testing.T) {
	s, owner := parkedMainEnv(t)
	for _, k := range []string{"HRK_MAIN", runner.MainSessionIDEnv, runner.MainOwnerEnv, mainNewsHarnessEnv} {
		t.Setenv(k, "")
	}
	t.Setenv("HRK_TASK", "t2278")
	promptNewsSeed(t, s, owner)
	out, reason := runPromptNews(t, parkedSessionID)
	if reason != "delivered" || !strings.Contains(out, " stopped") {
		t.Fatalf("reason %s, output %q", reason, out)
	}
	if got, isMain := runner.MainOwner(s, os.Getenv); !isMain || got != owner {
		t.Errorf("MainOwner = %q, %t; want %q, true", got, isMain, owner)
	}
	if res, inSession := checkMainSession(os.Getenv); !inSession || res.level != "ok" {
		t.Errorf("doctor in the parked main: %+v, in session %t", res, inSession)
	}
	if runner.InsideRunner(os.Getenv, parkedSessionID, s) {
		t.Error("spawn would refuse the parked main as a runner")
	}
}

// A runner parked into the daemon is no main: its original is never listed.
func TestParkedRunnerIsRefused(t *testing.T) {
	s, owner := parkedMainEnv(t)
	t.Setenv("HRK_TASK", "t2278")
	writeClaudeSession(t, os.Getenv("CLAUDE_CONFIG_DIR"), 100, map[string]string{"sessionId": "runner-original", "kind": "interactive", "parkedJobId": parkedJobID})
	promptNewsSeed(t, s, owner)
	if out, reason := runPromptNews(t, parkedSessionID); out != "" || reason != "not-main" {
		t.Errorf("reason %s, output %q", reason, out)
	}
	if !runner.InsideRunner(os.Getenv, parkedSessionID, s) {
		t.Error("a parked runner is not inside a runner")
	}
	if _, inSession := checkMainSession(os.Getenv); inSession {
		t.Error("doctor reports on a runner")
	}
}

// Resuming a session from another folder keeps the owner its tasks report to.
func TestMainLaunchKeepsTheRecordedOwnerOnResume(t *testing.T) {
	s := mainLaunchEnv(t)
	if err := s.RecordMainTranscript(promptMainID, "/p/a/main.jsonl", "/work/app"); err != nil {
		t.Fatal(err)
	}
	if err := recordMainLaunch(s, promptMainID, "", "/elsewhere"); err != nil {
		t.Fatal(err)
	}
	if got := s.MainSessionOwner(promptMainID); got != "/work/app" {
		t.Errorf("owner = %q, want the recorded /work/app", got)
	}
	// Without an owner on record (an ID-only entry) the launch's owner is taken.
	if err := s.RecordMainSession(promptOtherID); err != nil {
		t.Fatal(err)
	}
	if err := recordMainLaunch(s, promptOtherID, "", "/elsewhere"); err != nil {
		t.Fatal(err)
	}
	if got := s.MainSessionOwner(promptOtherID); got != "/elsewhere" {
		t.Errorf("owner = %q, want /elsewhere", got)
	}
}

// A main parked into a daemon that a runner started inherits that runner's
// HRK_TASK; its report must not land on the runner's task.
func TestReportInAParkedMainIsNotTheStarterRunners(t *testing.T) {
	s, _ := parkedMainEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	starter := &task.Task{Kind: "fix", Agent: "claude", Title: "starter", Owner: t.TempDir(), Cwd: t.TempDir(), Status: task.Running}
	if err := s.Create(starter); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HRK_TASK", starter.ID)
	t.Setenv("HRK_ATTEMPT", "")
	if _, err := runCLI("report", "done", "--summary", "from the parked main"); err == nil || !strings.Contains(err.Error(), "no task") {
		t.Errorf("report in a parked main: %v", err)
	}
	if got, err := s.Get(starter.ID); err != nil || got.Status != task.Running {
		t.Errorf("starter runner's task changed: %+v, %v", got, err)
	}
}

// In a parked main that inherited a starter runner's HRK_TASK, the runner
// hooks stay silent, heavy names the main, and a project command is not
// refused as a runner's; the link must still hold after the original's
// session file is gone.
func TestParkedMainIsNotTheStarterRunnerEverywhere(t *testing.T) {
	s, owner := parkedMainEnv(t)
	promptNewsSeed(t, s, owner)
	if _, reason := runPromptNews(t, parkedSessionID); reason != "delivered" {
		t.Fatalf("parked job not served: %s", reason)
	}
	t.Setenv("HRK_TASK", "t1")
	for name, check := range map[string]func(t *testing.T){
		"before": func(*testing.T) {},
		"after the original exited": func(t *testing.T) {
			removeOriginalSession(t)
		},
	} {
		check(t)
		if got := runnerTask(); got != "" {
			t.Errorf("%s: runnerTask = %q, want empty", name, got)
		}
		if err := refuseInsideRunner(); err != nil {
			t.Errorf("%s: project guard refused a parked main: %v", name, err)
		}
		body := `{"session_id":"` + parkedSessionID + `","cwd":"/","prompt":"x","hook_event_name":"UserPromptSubmit"}`
		for _, cmd := range []*cobra.Command{newTurnEndCommand(), newContextCommand(), newPromptGateCommand()} {
			var out strings.Builder
			cmd.SetIn(strings.NewReader(body))
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			if err := cmd.RunE(cmd, nil); err != nil || out.Len() != 0 {
				t.Errorf("%s: %s in a parked main: %v, output %q", name, cmd.Use, err, out.String())
			}
		}
		marker := filepath.Join(t.TempDir(), "started")
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = runHeavy(context.Background(), s, 1, nil, []string{"sh", "-c", `touch "$0"; sleep 0.3`, marker}, nil, &bytes.Buffer{}, &bytes.Buffer{})
		}()
		waitUntil(t, "heavy to start", func() bool { _, err := os.Stat(marker); return err == nil })
		st, _ := s.HeavyStatus(1)
		<-done
		if len(st.Holders) != 1 || st.Holders[0].Task != "main" {
			t.Errorf("%s: heavy holders = %+v, want task main", name, st.Holders)
		}
	}
}
