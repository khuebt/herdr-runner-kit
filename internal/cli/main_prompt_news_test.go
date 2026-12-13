package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
	"github.com/khuebt/herdr-runner-kit/internal/wait"
)

const (
	promptMainID  = "66882a45-a8a3-4922-b6ab-645154164000"
	promptOtherID = "66882a45-a8a3-4922-b6ab-645154164001"
)

// promptNewsSeed gives owner a running task, a cursor at the start of the log
// and one quiet news event, as a chain step's finished predecessor leaves.
func promptNewsSeed(t *testing.T, s *state.Store, owner string) *task.Task {
	t.Helper()
	tk := &task.Task{Kind: "fix", Agent: "claude", Title: "scratch", Owner: owner, Status: task.Running}
	tk.Herdr.PaneID = "w1:p1"
	if err := s.Create(tk); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCursor(state.CursorName(owner), 0); err != nil {
		t.Fatal(err)
	}
	appendNews(t, s, owner, tk.ID, "stopped", true)
	return tk
}

func appendNews(t *testing.T, s *state.Store, owner, id, typ string, quiet bool) {
	t.Helper()
	if err := s.Append(state.Event{Owner: owner, Task: id, Type: typ, Summary: typ + " " + id, Quiet: quiet}); err != nil {
		t.Fatal(err)
	}
}

// runPromptNews runs the UserPromptSubmit hook for session id and returns what
// it attached to the message and why it did or did not.
func runPromptNews(t *testing.T, id string) (out, reason string) {
	t.Helper()
	return runPromptNewsIn(t, id, "")
}

// runPromptNewsIn is runPromptNews for a main session writing transcript.
func runPromptNewsIn(t *testing.T, id, transcript string) (out, reason string) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"session_id": id, "cwd": t.TempDir(), "transcript_path": transcript})
	if err != nil {
		t.Fatal(err)
	}
	var stdout strings.Builder
	cmd := newPromptNewsCommand()
	cmd.SetIn(strings.NewReader(string(body)))
	cmd.SetOut(&stdout)
	reason = runPromptNewsHook(cmd)
	return stdout.String(), reason
}

// promptNewsEvents are the woke events: a delivery is recorded as a wake.
func promptNewsEvents(t *testing.T, s *state.Store) []state.Event {
	t.Helper()
	events, _, err := s.ReadEventsSince(0)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(events, func(ev state.Event) bool { return ev.Type != "woke" })
}

func TestPromptNewsHookAttachesQuietNewsOnce(t *testing.T) {
	s := mainLaunchEnv(t)
	owner := t.TempDir()
	t.Setenv("HRK_MAIN", strconv.Itoa(os.Getpid()))
	t.Setenv(runner.MainSessionIDEnv, promptMainID)
	t.Setenv(runner.MainOwnerEnv, owner)
	t.Setenv(mainNewsHarnessEnv, "claude")
	tk := promptNewsSeed(t, s, owner)

	out, reason := runPromptNews(t, promptMainID)
	if reason != "delivered" || !strings.HasPrefix(out, "herdr-runner-kit quiet news\n"+tk.ID+" stopped") {
		t.Fatalf("reason %s, output %q", reason, out)
	}
	end, _ := s.EventsEnd()
	if off, _, err := s.Cursor(state.CursorName(owner)); err != nil || off <= 0 || off >= end {
		t.Fatalf("cursor = %d (log end %d, err %v): not moved past the news", off, end, err)
	}
	if events := promptNewsEvents(t, s); len(events) != 1 || events[0].Owner != owner || events[0].Summary != tk.ID {
		t.Errorf("woke events = %+v, want one naming %s", events, tk.ID)
	}

	// The next message gets nothing, and no wait sees the line again.
	if out, reason := runPromptNews(t, promptMainID); out != "" || reason != "no-news" {
		t.Errorf("second message: reason %s, output %q", reason, out)
	}
	r, err := openRunner()
	if err != nil {
		t.Fatal(err)
	}
	lines, err := wait.TakeQuiet(r, wait.Options{Owner: owner}, func([]string) error { return nil })
	if err != nil || len(lines) != 0 {
		t.Errorf("a later take found %q (%v)", lines, err)
	}
	if len(promptNewsEvents(t, s)) != 1 {
		t.Error("a message without news recorded a wake")
	}
}

func TestPromptNewsHookStaysSilent(t *testing.T) {
	s := mainLaunchEnv(t)
	owner := t.TempDir()
	t.Setenv("HRK_MAIN", strconv.Itoa(os.Getpid()))
	t.Setenv(runner.MainSessionIDEnv, promptMainID)
	t.Setenv(runner.MainOwnerEnv, owner)
	t.Setenv(mainNewsHarnessEnv, "claude")
	tk := &task.Task{Kind: "fix", Agent: "claude", Title: "scratch", Owner: owner, Status: task.Running}
	tk.Herdr.PaneID = "w1:p1"
	if err := s.Create(tk); err != nil {
		t.Fatal(err)
	}
	cursor := state.CursorName(owner)

	// A folder that never waited has no cursor to deliver from.
	appendNews(t, s, owner, tk.ID, "stopped", true)
	if out, reason := runPromptNews(t, promptMainID); out != "" || reason != "no-news" {
		t.Fatalf("no cursor: reason %s, output %q", reason, out)
	}
	if _, found, _ := s.Cursor(cursor); found {
		t.Fatal("the hook created a cursor")
	}

	// No news at all.
	if err := s.SaveCursor(cursor, 0); err != nil {
		t.Fatal(err)
	}
	end, _ := s.EventsEnd()
	if err := s.SaveCursor(cursor, end); err != nil {
		t.Fatal(err)
	}
	if out, reason := runPromptNews(t, promptMainID); out != "" || reason != "no-news" {
		t.Fatalf("no news: reason %s, output %q", reason, out)
	}

	// Actionable news wakes the main session, with the quiet lines before it.
	if err := s.SaveCursor(cursor, 0); err != nil {
		t.Fatal(err)
	}
	appendNews(t, s, owner, tk.ID, "failed", false)
	if out, reason := runPromptNews(t, promptMainID); out != "" || reason != "no-news" {
		t.Fatalf("actionable news: reason %s, output %q", reason, out)
	}
	if off, _, _ := s.Cursor(cursor); off != 0 {
		t.Errorf("cursor moved to %d past news the wake still owes", off)
	}

	// Another wait holds the cursor, which the hook must not take from it.
	end, _ = s.EventsEnd()
	if err := s.SaveCursor(cursor, end); err != nil {
		t.Fatal(err)
	}
	appendNews(t, s, owner, tk.ID, "cleanable", true)
	unlock, err := s.LockCursor(cursor, "wait")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	stopAutoarm = func(context.Context, int) bool { t.Error("signalled a holder that is not the Stop hook"); return true }
	t.Cleanup(func() { stopAutoarm = signalAutoarm })
	if out, reason := runPromptNews(t, promptMainID); out != "" || reason != "locked" {
		t.Fatalf("held by a wait: reason %s, output %q", reason, out)
	}
	if len(promptNewsEvents(t, s)) != 0 {
		t.Error("a hook that delivered nothing recorded a wake")
	}
}

func TestPromptNewsHookServesOnlyItsMain(t *testing.T) {
	other := exec.CommandContext(t.Context(), "sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	former := exec.CommandContext(t.Context(), "true")
	if err := former.Run(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, pid, id, harness string
		recorded, delivers     bool
		runner                 bool
	}{
		{name: "main", pid: strconv.Itoa(os.Getpid()), id: promptMainID, delivers: true},
		{name: "unrelated process with matching recorded ID", pid: strconv.Itoa(other.Process.Pid), id: promptMainID, recorded: true},
		{name: "wrong session under main", pid: strconv.Itoa(os.Getpid()), id: promptOtherID, recorded: true},
		{name: "runner under main", pid: strconv.Itoa(os.Getpid()), id: promptMainID, recorded: true, runner: true},
		{name: "extension main", pid: strconv.Itoa(os.Getpid()), id: promptMainID, harness: "pi"},
		{name: "old printed marker", pid: "1", id: promptOtherID},
		{name: "unrecorded session without launch variables", id: promptOtherID},
		{name: "restored without launch variables", id: promptMainID, recorded: true, delivers: true},
		{name: "recorded ID with exited launch process", pid: strconv.Itoa(former.Process.Pid), id: promptMainID, recorded: true, delivers: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := mainLaunchEnv(t)
			owner := t.TempDir()
			if tc.recorded {
				if err := s.RecordMainTranscript(tc.id, "", owner); err != nil {
					t.Fatal(err)
				}
			}
			if tc.pid != "" {
				t.Setenv("HRK_MAIN", tc.pid)
				t.Setenv(runner.MainSessionIDEnv, promptMainID)
				t.Setenv(runner.MainOwnerEnv, owner)
			}
			if tc.harness != "" {
				t.Setenv(mainNewsHarnessEnv, tc.harness)
			}
			if tc.runner {
				t.Setenv("HRK_TASK", "t999")
			}
			promptNewsSeed(t, s, owner)
			out, reason := runPromptNews(t, tc.id)
			if tc.delivers {
				if reason != "delivered" || !strings.Contains(out, " stopped") {
					t.Fatalf("not delivered: reason %s, output %q", reason, out)
				}
				return
			}
			if out != "" || reason != "not-main" {
				t.Errorf("untrusted session: reason %s, output %q", reason, out)
			}
			if off, _, _ := s.Cursor(state.CursorName(owner)); off != 0 {
				t.Errorf("untrusted session moved the cursor to %d", off)
			}
			if len(promptNewsEvents(t, s)) != 0 {
				t.Error("untrusted session recorded a wake")
			}
		})
	}
}

// The Stop hook keeps quiet news in memory and offers it again, so the prompt
// hook must have it let go of the cursor before it delivers, and the Stop
// hook must not deliver the same lines afterwards. It must also stay a
// waiter: a turn that ends without a Stop hook leaves no other.
func TestPromptNewsHookTakesNewsFromARunningStopHook(t *testing.T) {
	s := mainLaunchEnv(t)
	owner := t.TempDir()
	t.Setenv("HRK_MAIN", strconv.Itoa(os.Getpid()))
	t.Setenv(runner.MainSessionIDEnv, promptMainID)
	t.Setenv(runner.MainOwnerEnv, owner)
	t.Setenv(mainNewsHarnessEnv, "claude")
	tk := promptNewsSeed(t, s, owner)

	armed := testRunner(t)
	armed.Store = s
	yield := make(chan os.Signal, 1)
	var stderr strings.Builder
	stopped := make(chan string, 1)
	go func() { stopped <- autoarmYielding(t.Context(), armed, owner, &stderr, yield) }()
	// It reads the quiet line, holds it back, and keeps the cursor.
	deadline := time.Now().Add(5 * time.Second)
	for {
		unlock, err := s.LockCursor(state.CursorName(owner), "probe")
		if err != nil {
			break
		}
		unlock()
		if time.Now().After(deadline) {
			t.Fatal("the Stop hook never took the cursor")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(400 * time.Millisecond)

	signalled := 0
	stopAutoarm = func(_ context.Context, pid int) bool {
		signalled++
		if pid != os.Getpid() {
			t.Errorf("asked to stop pid %d", pid)
		}
		yield <- syscall.SIGUSR1 // what the signal does to the real hook
		return true
	}
	t.Cleanup(func() { stopAutoarm = signalAutoarm })

	out, reason := runPromptNews(t, promptMainID)
	if reason != "delivered" || !strings.Contains(out, tk.ID+" stopped") || signalled != 1 {
		t.Fatalf("reason %s, signalled %d, output %q", reason, signalled, out)
	}

	// The Stop hook is still the waiter, and offers only what is new.
	select {
	case got := <-stopped:
		t.Fatalf("the Stop hook ended: %s, wake %q", got, stderr.String())
	case <-time.After(autoarmYieldPause + 500*time.Millisecond):
	}
	appendNews(t, s, owner, tk.ID, "failed", false)
	select {
	case got := <-stopped:
		if got != "wake-requested" || strings.Contains(stderr.String(), " stopped") || !strings.Contains(stderr.String(), tk.ID+" failed") {
			t.Errorf("Stop hook: reason %s, wake %q", got, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the Stop hook did not wake for later news")
	}
}

func TestSignalAutoarmOnlySignalsTheHook(t *testing.T) {
	start := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(t.Context(), "sh", append([]string{"-c", "sleep 60 & wait", "sh"}, args...)...)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		return cmd
	}
	notHook, hook := start("--other"), start("__autoarm")
	exited := make(chan error, 1)
	go func() { exited <- hook.Wait() }()
	time.Sleep(100 * time.Millisecond) // sh needs to exec

	if signalAutoarm(t.Context(), notHook.Process.Pid) {
		t.Error("signalled a process that is not the Stop hook")
	}
	if signalAutoarm(t.Context(), os.Getpid()) || signalAutoarm(t.Context(), 1) || signalAutoarm(t.Context(), 0) {
		t.Error("signalled itself or init")
	}
	if !signalAutoarm(t.Context(), hook.Process.Pid) {
		t.Fatal("did not signal the Stop hook")
	}
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("the Stop hook did not stop")
	}
	if signalAutoarm(t.Context(), hook.Process.Pid) {
		t.Error("signalled a process that is gone")
	}
}

// The Stop hook must register SIGUSR1: a Go process that did not ignores it,
// and the prompt hook would wait for a cursor that is never given up. The
// signal goes to the test process itself, which ignores it unless the hook
// registered it.
func TestAutoarmHookYieldsTheCursorOnSIGUSR1(t *testing.T) {
	s := mainLaunchEnv(t)
	owner := t.TempDir()
	t.Setenv("HRK_MAIN", strconv.Itoa(os.Getpid()))
	t.Setenv(runner.MainSessionIDEnv, promptMainID)
	t.Setenv(runner.MainOwnerEnv, owner)
	t.Setenv(mainNewsHarnessEnv, "claude")
	// A queued task keeps the hook waiting without touching herdr.
	if err := s.Create(&task.Task{Kind: "fix", Agent: "claude", Title: "scratch", Owner: owner, Status: task.Queued}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := newAutoarmCommand()
	cmd.SetIn(strings.NewReader(`{"session_id":"` + promptMainID + `","cwd":"` + owner + `"}`))
	cmd.SetContext(ctx)
	hook := make(chan string, 1)
	go func() { hook <- runAutoarmHook(cmd) }()

	cursor := state.CursorName(owner)
	held := func() bool {
		unlock, err := s.LockCursor(cursor, "probe")
		if err == nil {
			unlock()
		}
		return err != nil
	}
	waitFor := func(want bool, what string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); held() != want; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
		}
	}
	waitFor(true, "the Stop hook never took the cursor")
	if err := syscall.Kill(os.Getpid(), syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	waitFor(false, "the Stop hook kept the cursor after SIGUSR1: it did not register the signal")
	// It takes the cursor again once its pause is over.
	waitFor(true, "the Stop hook did not wait on after yielding")
	cancel()
	select {
	case reason := <-hook:
		if reason != "interrupted" {
			t.Errorf("hook reason = %s", reason)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the Stop hook did not end")
	}
}

// An actionable line the wake offered must not be lost when the prompt hook
// moves the cursor past it for the quiet lines that follow: the wake may only
// have been queued. The line is published again, marked as news to act on.
func TestPromptNewsHookRepeatsAnOfferedLineItMovesTheCursorPast(t *testing.T) {
	for _, typ := range []string{"failed", "needs-human", "done"} {
		t.Run(typ, func(t *testing.T) {
			s := mainLaunchEnv(t)
			owner := t.TempDir()
			t.Setenv("HRK_MAIN", strconv.Itoa(os.Getpid()))
			t.Setenv(runner.MainSessionIDEnv, promptMainID)
			t.Setenv(runner.MainOwnerEnv, owner)
			t.Setenv(mainNewsHarnessEnv, "claude")
			tk := promptNewsSeed(t, s, owner)
			name := state.CursorName(owner)
			// The seed's quiet line is delivered first, so only the sequence remains.
			if _, reason := runPromptNews(t, promptMainID); reason != "delivered" {
				t.Fatalf("seed: %s", reason)
			}
			appendNews(t, s, owner, tk.ID, typ, false)
			offeredTo, _ := s.EventsEnd()
			transcript := filepath.Join(t.TempDir(), "main.jsonl")
			if err := os.WriteFile(transcript, []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := s.SaveOffered(name, state.OfferedMark{Offset: offeredTo, Transcript: transcript, Size: 3}); err != nil {
				t.Fatal(err)
			}
			appendNews(t, s, owner, tk.ID, "cleanable", true)

			// The wake never reached the transcript: the actionable line still
			// waits for its wake, and holds the quiet line back with it.
			if out, reason := runPromptNewsIn(t, promptMainID, transcript); out != "" || reason != "no-news" {
				t.Fatalf("wake not in the transcript: reason %s, output %q", reason, out)
			}
			enqueued := func(path string) {
				f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = f.Close() }()
				// All that Claude records of a wake it only queued.
				record := fmt.Sprintf("{\"type\":\"queue-operation\",\"operation\":\"enqueue\",\"content\":%q}\n", "Stop hook feedback "+offerToken(offeredTo))
				if _, err := f.WriteString(record); err != nil {
					t.Fatal(err)
				}
			}
			// A transcript of another session does not stand in for this one's.
			other := filepath.Join(t.TempDir(), "other.jsonl")
			enqueued(other)
			if out, reason := runPromptNewsIn(t, promptMainID, other); out != "" || reason != "no-news" {
				t.Fatalf("wake in another session's transcript: reason %s, output %q", reason, out)
			}

			enqueued(transcript)
			out, reason := runPromptNewsIn(t, promptMainID, transcript)
			if reason != "delivered" || !strings.Contains(out, wait.NeedsActionMark+tk.ID+" "+typ) || !strings.Contains(out, tk.ID+" cleanable") ||
				strings.Contains(out, wait.NeedsActionMark+tk.ID+" cleanable") || !strings.Contains(out, "act on them as you would on a wake") {
				t.Fatalf("reason %s, output %q", reason, out)
			}
			end, _ := s.EventsEnd()
			if off, _, err := s.Cursor(name); err != nil || off <= offeredTo || off >= end {
				t.Fatalf("cursor = %d (offered to %d, log end %d, err %v)", off, offeredTo, end, err)
			}
			if events := promptNewsEvents(t, s); len(events) != 2 || events[1].Summary != tk.ID {
				t.Errorf("woke events = %+v, want a second one naming %s", events, tk.ID)
			}
			if out, reason := runPromptNewsIn(t, promptMainID, transcript); out != "" || reason != "no-news" {
				t.Errorf("second message: reason %s, output %q", reason, out)
			}
		})
	}
}

// A panic in the hook would exit with status 2, which blocks the message.
func TestPromptNewsHookNeverPanics(t *testing.T) {
	s := mainLaunchEnv(t)
	owner := t.TempDir()
	t.Setenv("HRK_MAIN", strconv.Itoa(os.Getpid()))
	t.Setenv(runner.MainSessionIDEnv, promptMainID)
	t.Setenv(runner.MainOwnerEnv, owner)
	t.Setenv(mainNewsHarnessEnv, "claude")
	promptNewsSeed(t, s, owner)
	former := takeQuietNews
	takeQuietNews = func(*runner.Runner, wait.Options, func([]string) error) ([]string, error) { panic("boom") }
	t.Cleanup(func() { takeQuietNews = former })
	if out, reason := runPromptNews(t, promptMainID); out != "" || reason != "error" {
		t.Errorf("reason %s, output %q", reason, out)
	}
}
