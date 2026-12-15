package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode"

	"github.com/khuebt/herdr-runner-kit/internal/config"
	"github.com/khuebt/herdr-runner-kit/internal/harness"
	"github.com/khuebt/herdr-runner-kit/internal/herdr"
	"github.com/khuebt/herdr-runner-kit/internal/install"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
	"github.com/khuebt/herdr-runner-kit/internal/wait"
)

func testRunner(t *testing.T) *runner.Runner {
	t.Helper()
	store, err := state.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	exec := func(ctx context.Context, _ string, args ...string) ([]byte, []byte, error) {
		if len(args) >= 2 && args[0] == "agent" && args[1] == "wait" {
			<-ctx.Done() // the agent stays busy
			return nil, nil, ctx.Err()
		}
		return []byte("{}"), nil, nil
	}
	return &runner.Runner{
		Store: store, Config: config.Default(), Bin: "/bin/hrk",
		Herdr:      &herdr.Client{Bin: "herdr", Exec: exec},
		Getenv:     func(string) string { return "" },
		StartAfter: func(string) error { return nil },
		Sleep:      func(time.Duration) {},
	}
}

func TestAutoarm(t *testing.T) {
	r := testRunner(t)
	var stderr strings.Builder
	if reason := autoarm(context.Background(), r, "/repo", &stderr); reason != "no-news" || stderr.Len() != 0 {
		t.Fatalf("nothing running: reason %s, %q", reason, stderr.String())
	}
	if _, found, _ := r.Store.Cursor(state.CursorName("/repo")); found {
		t.Fatal("a folder without tasks must not get a cursor")
	}

	tk := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: "fix login", Owner: "/repo", Gate: task.GateAuto, Status: task.Running}
	tk.Herdr.PaneID = "w1:p1"
	if err := r.Store.Create(tk); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		_, _ = r.Report(tk.ID, runner.ReportOptions{Status: task.Done, Summary: "Login fixed"})
	}()
	reason := autoarm(context.Background(), r, "/repo", &stderr)
	if reason != "wake-requested" || !strings.Contains(stderr.String(), tk.ID+" done · fix login · tab closes ") ||
		!strings.Contains(stderr.String(), " · Login fixed\n") {
		t.Fatalf("news: reason %s, %q", reason, stderr.String())
	}

	// While another wait holds the cursor, the hook stays quiet even with
	// a task still running.
	t2 := &task.Task{Kind: "fix", Agent: "claude", Prompt: "y", Title: "other", Owner: "/repo", Gate: task.GateAuto, Status: task.Running}
	t2.Herdr.PaneID = "w1:p2"
	if err := r.Store.Create(t2); err != nil {
		t.Fatal(err)
	}
	unlock, err := r.Store.LockCursor(state.CursorName("/repo"), "wait")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	// The refused hook still marks the main session active, which
	// postpones the flush of quiet news.
	marker := filepath.Join(r.Store.Dir(), "main-active-"+state.CursorName("/repo"))
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(marker, old, old); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if reason := autoarm(context.Background(), r, "/repo", &stderr); reason != "locked" || stderr.Len() != 0 {
		t.Fatalf("cursor held: reason %s, %q", reason, stderr.String())
	}
	if info, err := os.Stat(marker); err != nil || time.Since(info.ModTime()) > time.Minute {
		t.Errorf("activity marker not touched: %v", err)
	}
}

func TestAutoarmClosesFinishedRunnersOnTime(t *testing.T) {
	defer func(d time.Duration) { autoarmIdlePoll = d }(autoarmIdlePoll)
	autoarmIdlePoll = 20 * time.Millisecond
	r := testRunner(t)
	tk := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: "fix", Owner: "/repo", Gate: task.GateAuto, Status: task.Done}
	tk.Herdr.PaneID, tk.Herdr.TabID = "w1:p1", "w1:t1"
	tk.FinishedAt = time.Now().Add(2 * time.Second).Add(-runner.GCAge)
	if err := r.Store.Create(tk); err != nil {
		t.Fatal(err)
	}
	// Nothing runs, so wait is idle; the first hook stays until the runner
	// is due.
	first := make(chan string, 1)
	go func() { first <- autoarm(context.Background(), r, "/repo", &strings.Builder{}) }()
	time.Sleep(1300 * time.Millisecond)
	// A later turn's hook takes the lease over instead of piling up, and
	// closes the runner when it is due.
	second := make(chan string, 1)
	go func() { second <- autoarm(context.Background(), r, "/repo", &strings.Builder{}) }()
	if reason := <-first; reason != "handed-over" {
		t.Fatalf("first hook: reason %s", reason)
	}
	if got, _ := r.Store.Get(tk.ID); got.Herdr.Closed {
		t.Fatal("closed before it was due")
	}
	if reason := <-second; reason != "no-news" {
		t.Fatalf("second hook: reason %s", reason)
	}
	if got, _ := r.Store.Get(tk.ID); !got.Herdr.Closed {
		t.Fatal("not closed")
	}
}

// twoHooksAfterAWake leaves an older hook that holds the GC lease, idle
// before runners A and B started, and a newer hook that woke the main for
// A's done while B still runs. It returns A.
func twoHooksAfterAWake(t *testing.T, r *runner.Runner) *task.Task {
	t.Helper()
	defer func(d time.Duration) { t.Cleanup(func() { autoarmIdlePoll = d }) }(autoarmIdlePoll)
	autoarmIdlePoll = 20 * time.Millisecond
	newTask := func(title, pane string, status task.Status) *task.Task {
		tk := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: title, Owner: "/repo", Gate: task.GateAuto, Status: status}
		tk.Herdr.PaneID, tk.Herdr.TabID = pane, pane+"t"
		if status == task.Done {
			tk.FinishedAt = time.Now()
		}
		if err := r.Store.Create(tk); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	newTask("old", "w1:p1", task.Done)
	older, done := make(chan string, 1), make(chan struct{})
	go func() {
		defer close(done)
		older <- autoarm(t.Context(), r, "/repo", &strings.Builder{})
	}()
	// t.Context ends before cleanups run; the hook must be gone before the
	// poll is restored and the state removed.
	t.Cleanup(func() { <-done })
	gcLock := filepath.Join(r.Store.Dir(), "cursor-"+state.CursorName("/repo")+"-gc.lock")
	waitUntil(t, "the idle hook", func() bool { _, err := os.Stat(gcLock); return err == nil })

	a := newTask("A", "w1:p2", task.Running)
	newTask("B", "w1:p3", task.Running)
	var stderr strings.Builder
	newer := make(chan string, 1)
	go func() { newer <- autoarm(t.Context(), r, "/repo", &stderr) }()
	time.Sleep(300 * time.Millisecond) // the newer hook takes the cursor
	if _, err := r.Report(a.ID, runner.ReportOptions{Status: task.Done, Summary: "A done"}); err != nil {
		t.Fatal(err)
	}
	if reason := <-newer; reason != "wake-requested" || !strings.Contains(stderr.String(), a.ID+" done · A") {
		t.Fatalf("newer hook: reason %s, %q", reason, stderr.String())
	}
	// Time for the older hook to look several times and gather a burst. It
	// neither wakes the main again for A nor leaves: it still has the old
	// runner to close.
	time.Sleep(10*autoarmIdlePoll + 2*wait.BurstWindow)
	select {
	case reason := <-older:
		t.Fatalf("older hook left: %s", reason)
	default:
	}
	return a
}

func TestAutoarmOlderHookLeavesTheCursorForTheFetchOfANewerWake(t *testing.T) {
	r := testRunner(t)
	a := twoHooksAfterAWake(t, r)
	res, err := wait.Run(t.Context(), r, wait.Options{Owner: "/repo", AllNews: true, Timeout: 2 * time.Second})
	if err != nil || len(res.Lines) != 1 || !strings.Contains(res.Lines[0], a.ID+" done · A") {
		t.Fatalf("fetch: %q, %v", res.Lines, err)
	}
}

func TestAutoarmOffersALostWakeAgainBesideAnOlderHook(t *testing.T) {
	r := testRunner(t)
	a := twoHooksAfterAWake(t, r)
	// The wake never reached the session, so the next turn end clears its
	// mark and offers A again.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var stderr strings.Builder
	if reason := autoarm(ctx, r, "/repo", &stderr); reason != "wake-requested" || !strings.Contains(stderr.String(), a.ID+" done · A") {
		t.Fatalf("next hook: reason %s, %q", reason, stderr.String())
	}
}

func TestAutoarmSleepingForGCWakesForARunnerStartedOutsideTheTurn(t *testing.T) {
	defer func(d time.Duration) { autoarmIdlePoll = d }(autoarmIdlePoll)
	autoarmIdlePoll = 20 * time.Millisecond
	r := testRunner(t)
	// A finished runner keeps the idle hook until its GC, half an hour on.
	old := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: "old", Owner: "/repo", Gate: task.GateAuto, Status: task.Done}
	old.Herdr.PaneID, old.Herdr.TabID = "w1:p1", "w1:t1"
	old.FinishedAt = time.Now()
	if err := r.Store.Create(old); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var stderr strings.Builder
	hook := make(chan string, 1)
	go func() { hook <- autoarm(ctx, r, "/repo", &stderr) }()
	// The hook took the GC lease, so wait found nothing to watch.
	gcLock := filepath.Join(r.Store.Dir(), "cursor-"+state.CursorName("/repo")+"-gc.lock")
	waitUntil(t, "the idle hook", func() bool { _, err := os.Stat(gcLock); return err == nil })

	// While a foreground wait holds the cursor, a new line does not make the
	// hook give up its lease.
	unlock, err := r.Store.LockCursor(state.CursorName("/repo"), "wait")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Store.Append(state.Event{Owner: "/elsewhere", Type: "progress"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * autoarmIdlePoll)
	unlock()
	select {
	case reason := <-hook:
		t.Fatalf("left while the cursor was held: reason %s", reason)
	default:
	}

	// A runner started from a shell, not from a turn of the main.
	tk := &task.Task{Kind: "fix", Agent: "claude", Prompt: "y", Title: "from a shell", Owner: "/repo", Gate: task.GateAuto, Status: task.Running}
	tk.Herdr.PaneID = "w1:p2"
	if err := r.Store.Create(tk); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Report(tk.ID, runner.ReportOptions{Status: task.Done, Summary: "Shell fix done"}); err != nil {
		t.Fatal(err)
	}
	if reason := <-hook; reason != "wake-requested" || !strings.Contains(stderr.String(), tk.ID+" done · from a shell") {
		t.Fatalf("reason %s, %q", reason, stderr.String())
	}
}

func TestAutoarmNewerHookTakesTheCursorFromAnOlderOne(t *testing.T) {
	r := testRunner(t)
	tk := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: "fix", Owner: "/repo", Gate: task.GateAuto, Status: task.Running}
	tk.Herdr.PaneID = "w1:p1"
	if err := r.Store.Create(tk); err != nil {
		t.Fatal(err)
	}
	yield := make(chan os.Signal, 1)
	older := make(chan string, 1)
	go func() { older <- autoarmYielding(t.Context(), r, "/repo", &strings.Builder{}, yield) }()
	time.Sleep(300 * time.Millisecond) // the older hook watches the runner
	stopAutoarm = func(context.Context, int) bool { yield <- syscall.SIGUSR1; return true }
	t.Cleanup(func() { stopAutoarm = signalAutoarm })
	var stderr strings.Builder
	newer := make(chan string, 1)
	go func() { newer <- autoarm(t.Context(), r, "/repo", &stderr) }()
	if reason := <-older; reason != "superseded" {
		t.Fatalf("older hook: reason %s", reason)
	}
	if _, err := r.Report(tk.ID, runner.ReportOptions{Status: task.Done, Summary: "Fixed"}); err != nil {
		t.Fatal(err)
	}
	if reason := <-newer; reason != "wake-requested" || !strings.Contains(stderr.String(), tk.ID+" done · fix") {
		t.Fatalf("newer hook: reason %s, %q", reason, stderr.String())
	}
}

func TestAutoarmOfALabelledMainClosesOnlyItsOwnRunners(t *testing.T) {
	r := testRunner(t)
	const main = "a@/repo"
	if err := r.Store.SetMainProjects(main, []string{"shop"}); err != nil {
		t.Fatal(err)
	}
	var tasks []*task.Task
	for i, owner := range []string{main, task.ProjectOwner("shop"), task.ProjectOwner("web"), "b@/repo"} {
		tk := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: "fix", Owner: owner, Gate: task.GateAuto, Status: task.Done}
		tk.Herdr.PaneID, tk.Herdr.TabID = fmt.Sprintf("w1:p%d", i), fmt.Sprintf("w1:t%d", i)
		tk.FinishedAt = time.Now().Add(-runner.GCAge - time.Minute)
		if err := r.Store.Create(tk); err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, tk)
	}
	if reason := autoarm(context.Background(), r, main, &strings.Builder{}); reason != "no-news" {
		t.Fatalf("reason %s", reason)
	}
	for i, want := range []bool{true, true, false, false} {
		if got, _ := r.Store.Get(tasks[i].ID); got.Herdr.Closed != want {
			t.Errorf("%s of %s: closed = %v, want %v", tasks[i].ID, tasks[i].Owner, got.Herdr.Closed, want)
		}
	}
}

func TestWaitClosesDueRunnersWhileOthersRun(t *testing.T) {
	r := testRunner(t)
	busy := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: "busy", Owner: "/repo", Gate: task.GateAuto, Status: task.Running}
	busy.Herdr.PaneID = "w1:p1"
	old := &task.Task{Kind: "fix", Agent: "claude", Prompt: "y", Title: "old", Owner: "/repo", Gate: task.GateAuto, Status: task.Done}
	old.Herdr.PaneID, old.Herdr.TabID = "w1:p2", "w1:t2"
	old.FinishedAt = time.Now().Add(-runner.GCAge - time.Minute)
	other := &task.Task{Kind: "fix", Agent: "claude", Prompt: "z", Title: "other", Owner: "/elsewhere", Gate: task.GateAuto, Status: task.Done}
	other.Herdr.PaneID = "w2:p1"
	other.FinishedAt = old.FinishedAt
	for _, tk := range []*task.Task{busy, old, other} {
		if err := r.Store.Create(tk); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := wait.Run(context.Background(), r, wait.Options{Owner: "/repo", Timeout: 500 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Store.Get(old.ID); !got.Herdr.Closed {
		t.Fatal("the due runner is still open")
	}
	if got, _ := r.Store.Get(other.ID); got.Herdr.Closed {
		t.Fatal("closed another owner's runner")
	}
}

func TestWhileAliveEndsWithTheProcess(t *testing.T) {
	aliveEvery = 10 * time.Millisecond
	t.Cleanup(func() { aliveEvery = 5 * time.Second })
	proc := exec.Command("sleep", "60")
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	ctx := whileAlive(context.Background(), proc.Process.Pid)
	select {
	case <-ctx.Done():
		t.Fatal("cancelled while the process runs")
	case <-time.After(50 * time.Millisecond):
	}
	_ = proc.Process.Kill()
	_ = proc.Wait()
	select {
	case <-ctx.Done():
		if reason := autoarmContextReason(ctx); reason != "parent-gone" {
			t.Errorf("exit reason = %s", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("not cancelled after the process died")
	}
}

func TestWithEnvReplaces(t *testing.T) {
	got := withEnv([]string{"A=1", "TOKEN=", "B=2", "TOKEN=old"}, "TOKEN", "new")
	if strings.Join(got, " ") != "A=1 B=2 TOKEN=new" {
		t.Fatalf("got %q", got)
	}
}

func TestWhileAliveEndsWithItsParent(t *testing.T) {
	if os.Getenv("HRK_TEST_ORPHAN") == "1" {
		// Child: watch a live PID (init) and report when the watch ends.
		aliveEvery = 10 * time.Millisecond
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		<-whileAlive(ctx, 1).Done()
		if ctx.Err() != nil {
			return
		}
		_ = os.WriteFile(os.Getenv("HRK_TEST_OUT"), []byte("ended"), 0o600)
		return
	}
	out := filepath.Join(t.TempDir(), "out")
	// sh starts the test binary in the background and exits, orphaning it.
	sh := exec.Command("sh", "-c", `"$0" -test.run '^TestWhileAliveEndsWithItsParent$' & sleep 0.3`, os.Args[0])
	sh.Env = append(os.Environ(), "HRK_TEST_ORPHAN=1", "HRK_TEST_OUT="+out)
	if err := sh.Run(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, _ := os.ReadFile(out); string(data) == "ended" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the orphaned watch did not end")
}

func TestAutoarmLeavesTheStateOfAnotherSessionUnopened(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	t.Setenv("HRK_STATE_DIR", dir)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HRK_MAIN", "")
	t.Setenv("HRK_TASK", "")
	cmd := newAutoarmCommand()
	cmd.SetIn(strings.NewReader(`{"session_id":"other-id","cwd":"/tmp"}`))
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("state opened for another session: %v", err)
	}
}

func TestMainNewsHookProcess(_ *testing.T) {
	name := os.Getenv("HRK_TEST_NEWS_COMMAND")
	if name == "" {
		return
	}
	cmd := NewRootCommand()
	cmd.SetArgs(append([]string{name}, os.Args[slices.Index(os.Args, "--")+1:]...))
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func TestMainNewsHookTrust(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	shim := filepath.Join(root, "hrk")
	script := "#!/bin/sh\nexport HRK_TEST_NEWS_COMMAND=\"$1\"\nshift\nexec " + harness.ShellQuote(exe) + " -test.run '^TestMainNewsHookProcess$' -- \"$@\"\n"
	if err := os.WriteFile(shim, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	other := exec.CommandContext(t.Context(), "sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	former := exec.CommandContext(t.Context(), "true")
	if err := former.Run(); err != nil {
		t.Fatal(err)
	}
	const mainID = "66882a45-a8a3-4922-b6ab-645154164000"
	const otherID = "66882a45-a8a3-4922-b6ab-645154164001"
	for _, tc := range []struct {
		name, pid, id                  string
		recorded, delivers, background bool
		runner                         bool
	}{
		{name: "main", pid: strconv.Itoa(os.Getpid()), id: mainID, delivers: true},
		{name: "unrelated process with matching recorded ID", pid: strconv.Itoa(other.Process.Pid), id: mainID, recorded: true},
		{name: "wrong session under main", pid: strconv.Itoa(os.Getpid()), id: otherID, recorded: true},
		{name: "runner under main", pid: strconv.Itoa(os.Getpid()), id: mainID, recorded: true, runner: true},
		{name: "old printed marker", pid: "1", id: otherID},
		{name: "restored without launch variables", id: mainID, recorded: true, delivers: true},
		{name: "recorded ID with exited launch process", pid: strconv.Itoa(former.Process.Pid), id: mainID, recorded: true, delivers: true, background: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := mainLaunchEnv(t)
			cwd, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			if out, err := exec.CommandContext(t.Context(), "git", "init", "-q").CombinedOutput(); err != nil {
				t.Fatalf("init scratch repo: %v %s", err, out)
			}
			owner := t.TempDir()
			t.Setenv(runner.MainSessionIDEnv, "")
			if tc.recorded {
				if err := s.RecordMainTranscript(tc.id, "", owner); err != nil {
					t.Fatal(err)
				}
			}
			if tc.pid != "" {
				t.Setenv("HRK_MAIN", tc.pid)
				t.Setenv(runner.MainSessionIDEnv, mainID)
				t.Setenv(runner.MainOwnerEnv, owner)
			}
			t.Setenv("CLAUDE_CODE_SESSION_ID", tc.id)
			if tc.runner {
				t.Setenv("HRK_TASK", "t999")
			}
			t.Setenv("CLAUDE_JOB_DIR", "")
			if tc.background {
				t.Setenv("CLAUDE_JOB_DIR", t.TempDir())
			}
			for _, folder := range []string{owner, cwd} {
				tk := &task.Task{Kind: "fix", Agent: "claude", Title: "scratch news", Owner: folder, Status: task.Done, FinishedAt: time.Now()}
				if err := s.Create(tk); err != nil {
					t.Fatal(err)
				}
				if err := s.SaveCursor(state.CursorName(folder), 0); err != nil {
					t.Fatal(err)
				}
				for _, typ := range []string{"held", "done"} {
					if err := s.Append(state.Event{Owner: folder, Task: tk.ID, Type: typ, Summary: "scratch news arrived"}); err != nil {
						t.Fatal(err)
					}
				}
			}
			body, err := json.Marshal(map[string]string{"session_id": tc.id, "cwd": cwd})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			hook := func() ([]byte, error) {
				cmd := exec.CommandContext(ctx, "sh", "-c", install.HookCommand(shim))
				cmd.Stdin = strings.NewReader(string(body))
				return cmd.CombinedOutput()
			}
			out, err := hook()
			wantReason := "not-main"
			if tc.delivers {
				wantReason = "wake-requested"
				if tc.background {
					wantReason = "wake-requested-background"
				}
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 2 || strings.Count(string(out), "scratch news arrived") != 2 {
					t.Fatalf("Stop hook did not offer news: %q (%v)", out, err)
				}
			} else {
				if err != nil || len(out) != 0 {
					t.Errorf("untrusted Stop hook ran: %q (%v)", out, err)
				}
				if out, err := exec.CommandContext(ctx, shim, "wait", "--timeout=1s").CombinedOutput(); err != nil || len(out) != 0 {
					t.Errorf("untrusted wait ran: %q (%v)", out, err)
				}
				if s.IsMainSession(tc.id) != tc.recorded {
					t.Error("untrusted session registered itself as a main")
				}
				for _, folder := range []string{owner, cwd} {
					marker := filepath.Join(s.Dir(), "main-active-"+state.CursorName(folder))
					if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("untrusted session marked %s active: %v", folder, err)
					}
				}
			}
			checkEvents := func(exits, wakes int) {
				t.Helper()
				events, _, err := s.ReadEventsSince(0)
				if err != nil {
					t.Fatal(err)
				}
				for _, ev := range events {
					switch ev.Type {
					case "autoarm-exit":
						exits--
						if ev.Summary != wantReason || ev.SessionID != tc.id {
							t.Errorf("unexpected exit event: %+v", ev)
						}
					case "woke":
						wakes--
					}
				}
				if exits != 0 || wakes != 0 {
					t.Errorf("event counts differ by %d exits and %d wakes", exits, wakes)
				}
			}
			checkEvents(1, 0)
			for _, folder := range []string{owner, cwd} {
				if off, found, err := s.Cursor(state.CursorName(folder)); err != nil || !found || off != 0 {
					t.Errorf("cursor for %s: offset=%d found=%t err=%v", folder, off, found, err)
				}
			}
			if tc.delivers {
				// Discard the first wake output, as if Claude failed to start a turn:
				// the hook has no transcript to show the wake was received, so it
				// offers the same lines again, under the offer of its own log offset.
				var exit *exec.ExitError
				offerSuffix := regexp.MustCompile(` \(offer \d+\)\n$`)
				if again, err := hook(); !errors.As(err, &exit) || exit.ExitCode() != 2 || offerSuffix.ReplaceAllString(string(again), "") != offerSuffix.ReplaceAllString(string(out), "") {
					t.Fatalf("pending news was not offered again: %q (%v)", again, err)
				}
				checkEvents(2, 0)
				for attempt := range 2 {
					got, err := exec.CommandContext(ctx, shim, "wait", "--all-news", "--timeout=1s").CombinedOutput()
					wantLines := 0
					if attempt == 0 {
						wantLines = 2
					}
					if err != nil || strings.Count(string(got), "scratch news arrived") != wantLines {
						t.Fatalf("foreground wait: %q (%v)", got, err)
					}
				}
				if off, _, err := s.Cursor(state.CursorName(owner)); err != nil || off <= 0 {
					t.Errorf("foreground wait did not advance its cursor: offset=%d err=%v", off, err)
				}
				checkEvents(2, 1)
			}
		})
	}
}

func TestAutoarmLogsQuietExits(t *testing.T) {
	s := mainLaunchEnv(t)
	t.Setenv("HRK_MAIN", strconv.Itoa(os.Getpid()))
	if err := exec.CommandContext(t.Context(), "git", "init", "-q").Run(); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	const session = "66882a45-a8a3-4922-b6ab-645154164000"
	payload := `{"session_id":"` + session + `"}`
	for _, body := range []string{`{`, payload} {
		cmd := newAutoarmCommand()
		cmd.SetIn(strings.NewReader(body))
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Create(&task.Task{Owner: cwd, Status: task.Done, FinishedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	cmd := newAutoarmCommand()
	cmd.SetIn(strings.NewReader(payload))
	if err := cmd.ExecuteContext(ctx); err != nil {
		t.Fatal(err)
	}
	events, _, err := s.ReadEventsSince(0)
	if err != nil {
		t.Fatal(err)
	}
	var reasons []string
	for _, ev := range events {
		if ev.Type == "autoarm-exit" {
			reasons = append(reasons, ev.Summary)
		}
	}
	if want := []string{"error", "no-news", "timeout"}; !slices.Equal(reasons, want) {
		t.Errorf("exit reasons = %v, want %v", reasons, want)
	}
}

func TestAlreadyWaitingNamesTheHolder(t *testing.T) {
	for holder, want := range map[string]string{
		"hook": "already waiting: the main session's auto re-arm hook holds this cursor (pid 7); it wakes you on news",
		"wait": "already waiting: another hrk wait holds this cursor (pid 7)",
		"":     "already waiting: another wait holds this cursor",
	} {
		if got := alreadyWaiting(&state.HeldError{Holder: holder, PID: 7}); got != want {
			t.Errorf("%q: got %q", holder, got)
		}
	}
}

func TestAutoarmRecordsTheMainTranscript(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	t.Setenv("HRK_STATE_DIR", dir)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HRK_MAIN", strconv.Itoa(os.Getpid()))
	t.Setenv(runner.MainSessionIDEnv, "main-id")
	t.Setenv(mainNewsHarnessEnv, "claude")
	t.Setenv("HRK_TASK", "")
	store, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// A line from before transcripts were kept holds the id only.
	if err := os.WriteFile(filepath.Join(dir, "main-sessions"), []byte("old-id\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	cmd := newAutoarmCommand()
	cmd.SetIn(strings.NewReader(`{"session_id":"main-id","transcript_path":"/home/user/.claude/projects/demo/main-id.jsonl","cwd":"` + cwd + `"}`))
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	// The owner the hook watches, so spawn reports to it from any folder.
	want := []state.MainSession{{ID: "old-id"}, {ID: "main-id", Transcript: "/home/user/.claude/projects/demo/main-id.jsonl", Owner: cwd}}
	if got := store.MainSessions(); !slices.Equal(got, want) {
		t.Errorf("main sessions = %+v, want %+v", got, want)
	}
	if !state.MainSessionListed(dir, "old-id") || !state.MainSessionListed(dir, "main-id") || state.MainSessionListed(dir, want[1].Transcript) {
		t.Error("MainSessionListed must match ids only, old and new lines alike")
	}
	// A later arm without a transcript keeps the recorded one.
	if err := store.RecordMainSession("main-id"); err != nil {
		t.Fatal(err)
	}
	if got := store.MainSessions(); !slices.Equal(got, want) {
		t.Errorf("after a re-record = %+v, want %+v", got, want)
	}
}

// runHook runs the auto re-arm hook as a session hrk main did not start.
func runHook(t *testing.T, id string) {
	t.Helper()
	cmd := newAutoarmCommand()
	cmd.SetIn(strings.NewReader(`{"session_id":"` + id + `","cwd":"` + t.TempDir() + `"}`))
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
}

func TestAutoarmKeepsARestoredMainSessionListed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	t.Setenv("HRK_STATE_DIR", dir)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HRK_MAIN", "") // herdr restored it without the environment
	t.Setenv("HRK_TASK", "")
	store, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecordMainSession("restored"); err != nil {
		t.Fatal(err)
	}
	// Main sessions of other folders start while the restored one keeps
	// taking turns.
	for i := range 8 {
		if err := store.RecordMainSession("other-" + strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
		runHook(t, "restored")
	}
	if !store.IsMainSession("restored") {
		t.Errorf("restored main session fell out: %+v", store.MainSessions())
	}
}

func TestAutoarmNeverListsAnotherSession(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	t.Setenv("HRK_STATE_DIR", dir)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HRK_MAIN", "")
	t.Setenv("HRK_TASK", "")
	store, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecordMainSession("main-id"); err != nil {
		t.Fatal(err)
	}
	runHook(t, "other-id")
	if want := []state.MainSession{{ID: "main-id"}}; !slices.Equal(store.MainSessions(), want) {
		t.Errorf("main sessions = %+v, want %+v", store.MainSessions(), want)
	}
}

func TestNewestMainSession(t *testing.T) {
	sessions := []state.MainSession{
		{ID: "a", Transcript: "/h/.claude/projects/-home-u-repo/a.jsonl"},
		{ID: "b", Transcript: "/h/.claude/projects/-home-u-other/b.jsonl"},
		{ID: "c", Transcript: "/h/.claude/projects/-home-u-repo/c.jsonl"},
		{ID: "d"},
		{ID: "e", Transcript: "/h/.claude/projects/-home-u--herdr-wt-my-repo/e.jsonl"},
	}
	for dir, want := range map[string]string{
		"/home/u/repo":              "c",
		"/home/u/other":             "b",
		"/home/u/.herdr/wt/my_repo": "e",
		"/home/u/none":              "",
	} {
		if got, _ := newestMainSession(sessions, dir, ""); got != want {
			t.Errorf("%s: got %q, want %q", dir, got, want)
		}
	}
}

func TestMainResumePrintsTheResumeCommand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	t.Setenv("HRK_STATE_DIR", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HERDR_PANE_ID", "") // outside herdr: this folder's newest main session
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	store, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	project := strings.Map(func(r rune) rune {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return r
		}
		return '-'
	}, cwd)
	if err := store.RecordMainTranscript("here-id", filepath.Join("/h/.claude/projects", project, "here-id.jsonl"), ""); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordMainSession("elsewhere-id"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--resume"}, " --resume here-id\n"},
		{[]string{"--resume", "given-id"}, " --resume given-id\n"},
	} {
		var out strings.Builder
		cmd := newMainCommand()
		cmd.SetArgs(tc.args)
		cmd.SetOut(&out)
		cmd.SetErr(&strings.Builder{})
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); !strings.HasPrefix(got, "HRK_MAIN_OWNER=") || !strings.Contains(got, "export HRK_MAIN=$$;") || !strings.Contains(got, " claude --settings ") || !strings.HasSuffix(got, tc.want) {
			t.Errorf("%v: got %q", tc.args, got)
		}
	}
	cmd := newMainCommand()
	cmd.SetArgs([]string{"given-id"})
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&strings.Builder{})
	if err := cmd.Execute(); err == nil {
		t.Error("an id without --resume must be refused")
	}
}

func TestNewestMainSessionOfALabel(t *testing.T) {
	const folder = "/h/.claude/projects/-repo/"
	sessions := []state.MainSession{
		{ID: "review", Transcript: folder + "review.jsonl", Owner: "review@/repo"},
		{ID: "plain-old", Transcript: folder + "plain-old.jsonl", Owner: "/repo"},
		{ID: "plain", Transcript: folder + "plain.jsonl", Owner: "/repo"},
	}
	if got, err := newestMainSession(sessions, "/repo", "review@/repo"); err != nil || got != "review" {
		t.Errorf("--name review: %q, %v", got, err)
	}
	if got, err := newestMainSession(sessions, "/repo", "other@/repo"); err != nil || got != "" {
		t.Errorf("--name other: %q, %v", got, err)
	}
	if _, err := newestMainSession(sessions, "/repo", ""); err == nil || !strings.Contains(err.Error(), "(none), review") {
		t.Errorf("several labels without --name: %v", err)
	}
	if got, err := newestMainSession(sessions[1:], "/repo", ""); err != nil || got != "plain" {
		t.Errorf("one label: %q, %v", got, err)
	}
}

func TestResumeIDPrefersThePaneSession(t *testing.T) {
	t.Setenv("HRK_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	if id, err := resumeID([]string{"given"}, func() string { return "pane-id" }, ""); err != nil || id != "given" {
		t.Errorf("an id given: %q, %v", id, err)
	}
	if id, err := resumeID(nil, func() string { return "pane-id" }, ""); err != nil || id != "pane-id" {
		t.Errorf("in a herdr pane: %q, %v", id, err)
	}
	// Without a pane session, nor a main session of this folder, the error
	// says how to name one.
	if _, err := resumeID(nil, func() string { return "" }, ""); err == nil || !strings.Contains(err.Error(), "hrk main --exec --resume <session-id>") {
		t.Errorf("nothing to resume: %v", err)
	}
}

func TestAutoarmKeepsMainOwnerWhenHookCwdChanges(t *testing.T) {
	for _, recorded := range []bool{false, true} {
		t.Run(fmt.Sprint(recorded), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "state")
			t.Setenv("HRK_STATE_DIR", dir)
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("HRK_MAIN", strconv.Itoa(os.Getpid()))
			t.Setenv(runner.MainSessionIDEnv, "main-id")
			t.Setenv(mainNewsHarnessEnv, "claude")
			t.Setenv("HRK_TASK", "")
			owner := t.TempDir()
			t.Setenv(runner.MainOwnerEnv, owner)
			store, err := state.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			if recorded {
				t.Setenv("HRK_MAIN", "")
				t.Setenv(runner.MainOwnerEnv, "")
				if err := store.RecordMainTranscript("main-id", "", owner); err != nil {
					t.Fatal(err)
				}
			}
			cmd := newAutoarmCommand()
			cmd.SetIn(strings.NewReader(`{"session_id":"main-id","cwd":"` + t.TempDir() + `"}`))
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if got := store.MainSessionOwner("main-id"); got != owner {
				t.Fatalf("owner = %q, want %q", got, owner)
			}
		})
	}
}

func TestNewestMainSessionIgnoresTypedIdentities(t *testing.T) {
	for _, id := range []string{"same-uuid", "/path-like/id"} {
		sessions := []state.MainSession{
			{ID: id, Transcript: "/claude/projects/-repo/old.jsonl"},
			{Harness: task.Pi, ID: id, Transcript: "/claude/projects/-repo/pi.jsonl"},
			{Harness: task.Omp, ID: "newer", Transcript: "/claude/projects/-repo/omp.jsonl"},
		}
		if got, _ := newestMainSession(sessions, "/repo", ""); got != id {
			t.Fatalf("resume = %q, want Claude %q", got, id)
		}
		if got, _ := newestMainSession(sessions[1:], "/repo", ""); got != "" {
			t.Fatalf("typed identity used for Claude resume: %q", got)
		}
	}
}

// A wake the main session received and answered without fetching the news
// must not be repeated: the Stop hook offers each line once, new news still
// wakes it, and a fetch afterwards still delivers every line that was never
// fetched.
func TestAutoarmOffersALineOnceWhateverTheMainAnswers(t *testing.T) {
	r := testRunner(t)
	owner := "/repo"
	transcript := filepath.Join(t.TempDir(), "main.jsonl")
	if err := os.WriteFile(transcript, []byte("{\"type\":\"user\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	newTask := func(title, pane string) *task.Task {
		tk := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: title, Owner: owner, Gate: task.GateAuto, Status: task.Running}
		tk.Herdr.PaneID = pane
		if err := r.Store.Create(tk); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	first, second := newTask("first", "w1:p1"), newTask("second", "w1:p2")
	reportLater := func(tk *task.Task, summary string) {
		go func() {
			time.Sleep(100 * time.Millisecond)
			_, _ = r.Report(tk.ID, runner.ReportOptions{Status: task.Done, Summary: summary})
		}()
	}
	// hook is one Stop hook run, cut short after a moment when it offers nothing.
	hook := func(wait time.Duration) (string, string) {
		var stderr strings.Builder
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		reason := autoarmServing(ctx, r, owner, &stderr, nil, transcript)
		return reason, stderr.String()
	}
	// received is Claude taking the wake into the transcript.
	received := func(offer string) {
		f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		if _, err := fmt.Fprintf(f, "{\"type\":\"queue-operation\",\"content\":%q}\n", offer); err != nil {
			t.Fatal(err)
		}
	}

	reportLater(first, "first done")
	reason, out := hook(5 * time.Second)
	if reason != "wake-requested" || !strings.Contains(out, first.ID+" done") {
		t.Fatalf("first wake: reason %s, %q", reason, out)
	}

	// A wake that never reached Claude delivered nothing: the next turn end
	// offers the same line again.
	reason, again := hook(5 * time.Second)
	if reason != "wake-requested" || again != out {
		t.Fatalf("a wake that was never received: reason %s, %q", reason, again)
	}

	// Claude received it and answers with plain text, never fetching. Every
	// later turn end must leave the line alone, however often the hook runs.
	received(again)
	for i := range 3 {
		if reason, out := hook(700 * time.Millisecond); reason == "wake-requested" || out != "" {
			t.Fatalf("turn end %d offered the line again: reason %s, %q", i+1, reason, out)
		}
	}

	// New news wakes the main again, and only its own line is offered.
	reportLater(second, "second done")
	reason, out = hook(5 * time.Second)
	if reason != "wake-requested" || !strings.Contains(out, second.ID+" done") || strings.Contains(out, first.ID+" done") {
		t.Fatalf("second wake: reason %s, %q", reason, out)
	}
	received(out)

	// The fetch still delivers both, since nothing was marked delivered.
	var got []string
	res, err := wait.RunWithOutput(context.Background(), r, wait.Options{Owner: owner, AllNews: true, Timeout: time.Second},
		func(lines []string) error { got = lines; return nil })
	if err != nil || len(res.Lines) != 2 || len(got) != 2 || !strings.HasPrefix(got[0], first.ID+" done") || !strings.HasPrefix(got[1], second.ID+" done") {
		t.Fatalf("fetch: %v, %v", got, err)
	}
	// Once fetched, nothing is pending, so the hook offers nothing.
	if reason, out := hook(700 * time.Millisecond); reason == "wake-requested" || out != "" {
		t.Fatalf("after the fetch: reason %s, %q", reason, out)
	}
}

func TestTranscriptHas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	// The token straddles the 1 MiB chunk edge, and an older copy sits before from.
	pad := strings.Repeat("x", 1<<20-3)
	if err := os.WriteFile(path, []byte("offer 7 "+pad+"offer 7"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !transcriptHas(path, 8, "offer 7") {
		t.Error("token across a chunk edge not found")
	}
	if transcriptHas(path, int64(len(pad))+9, "offer 7") {
		t.Error("token before the offset counted")
	}
	if !transcriptHas(path, 1<<40, "offer 7") {
		t.Error("a replaced file is read whole")
	}
	if transcriptHas("", 0, "offer 7") || transcriptHas(path+".none", 0, "offer 7") {
		t.Error("no transcript proves nothing")
	}
}

func TestSettleOfferKeepsOnlyAWakeThisSessionReceived(t *testing.T) {
	r := testRunner(t)
	opts := wait.Options{Owner: "/repo"}
	name := state.CursorName("/repo")
	if err := r.Store.SaveCursor(name, 0); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mine, old := filepath.Join(dir, "mine.jsonl"), filepath.Join(dir, "old.jsonl")
	for _, p := range []string{mine, old} {
		if err := os.WriteFile(p, []byte("{}\n(offer 123)\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	standing := func() bool {
		_, ok, err := wait.Offered(r.Store, opts)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	mark := func(offset int64, transcript string) {
		if err := wait.MarkOffered(r.Store, opts, state.OfferedMark{Offset: offset, Transcript: transcript, Size: 3}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name       string
		offset     int64
		marked, in string
		keep       bool
	}{
		{"received", 123, mine, mine, true},
		{"offer 12 is not offer 123", 12, mine, mine, false},
		{"wake enqueued in a session that exited", 123, old, mine, false},
		{"no transcript", 123, mine, "", false},
	} {
		mark(tc.offset, tc.marked)
		if err := settleOffer(r.Store, opts, tc.in); err != nil || standing() != tc.keep {
			t.Errorf("%s: kept = %v (%v), want %v", tc.name, standing(), err, tc.keep)
		}
	}
}
