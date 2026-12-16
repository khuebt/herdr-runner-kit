package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/herdr"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
	"github.com/khuebt/herdr-runner-kit/internal/wait"
)

// leaseFile is the lock file of the hook that serves owner.
func leaseFile(r *runner.Runner, owner string) string {
	return filepath.Join(r.Store.Dir(), "cursor-"+state.CursorName(owner)+"-lease.lock")
}

// waitLease waits until the lease of /repo names pid as its holder; a lock
// file keeps the last holder's name, so pid must be one that took it last.
func waitLease(t *testing.T, r *runner.Runner, pid int) {
	t.Helper()
	want := autoarmHolder + " " + strconv.Itoa(pid)
	waitUntil(t, "the lease of "+want, func() bool {
		data, _ := os.ReadFile(leaseFile(r, "/repo"))
		return strings.TrimSpace(string(data)) == want
	})
}

// waitIdleHook waits until the hook of /repo is past its first offer, which
// settles for a second after a task changed, and sleeps without the cursor.
func waitIdleHook(t *testing.T, r *runner.Runner) {
	t.Helper()
	waitLease(t, r, os.Getpid())
	time.Sleep(1200 * time.Millisecond)
	waitUntil(t, "the idle hook", func() bool {
		unlock, err := r.Store.LockCursor(state.CursorName("/repo"), "probe")
		if err == nil {
			unlock()
		}
		return err == nil
	})
}

// testHook is a Stop hook of /repo run in the test process. All of them
// share the test's PID, so handOverAutoarm is replaced to end the hook a
// newer one asks, as SIGUSR2 ends a real one.
type testHook struct {
	stop   context.CancelCauseFunc
	reason chan string
	stderr strings.Builder
}

func startHook(t *testing.T, r *runner.Runner) *testHook {
	ctx, stop := context.WithCancelCause(t.Context())
	h := &testHook{stop: stop, reason: make(chan string, 1)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.reason <- autoarm(ctx, r, "/repo", &h.stderr)
	}()
	t.Cleanup(func() { stop(nil); <-done })
	return h
}

// stubHandOver replaces handOverAutoarm for the test with ask, and
// shortens the idle poll. Both are set before any hook starts.
func stubHandOver(t *testing.T, ask func() bool) {
	poll, handOver := autoarmIdlePoll, handOverAutoarm
	t.Cleanup(func() { autoarmIdlePoll, handOverAutoarm = poll, handOver })
	autoarmIdlePoll = 20 * time.Millisecond
	handOverAutoarm = func(context.Context, int) bool { return ask() }
}

func leaseTask(t *testing.T, r *runner.Runner, title string, status task.Status, finishedAgo time.Duration) *task.Task {
	t.Helper()
	tk := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: title, Owner: "/repo", Gate: task.GateAuto, Status: status}
	tk.Herdr.PaneID, tk.Herdr.TabID = "w1:"+title, "w1:t"+title
	if status == task.Done {
		tk.FinishedAt = time.Now().Add(-finishedAgo)
	}
	if err := r.Store.Create(tk); err != nil {
		t.Fatal(err)
	}
	return tk
}

func finishTask(t *testing.T, r *runner.Runner, tk *task.Task) {
	t.Helper()
	if _, err := r.Report(tk.ID, runner.ReportOptions{Status: task.Done, Summary: "finished"}); err != nil {
		t.Fatal(err)
	}
}

func receive(t *testing.T, what string, ch <-chan string) string {
	t.Helper()
	select {
	case reason := <-ch:
		return reason
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not exit", what)
		return ""
	}
}

// fetchOne is the foreground fetch a wake asks for: it must get tk's line.
func fetchOne(t *testing.T, r *runner.Runner, tk *task.Task) {
	t.Helper()
	res, err := wait.Run(t.Context(), r, wait.Options{Owner: "/repo", AllNews: true, Timeout: time.Second})
	if err != nil || len(res.Lines) != 1 || !strings.Contains(res.Lines[0], tk.ID+" done") {
		t.Fatalf("fetch: %q, %v", res.Lines, err)
	}
}

func TestAutoarmNewerHookTakesTheLeaseOver(t *testing.T) {
	older := make(chan *testHook, 1)
	stubHandOver(t, func() bool {
		(<-older).stop(errHandedOver)
		return true
	})
	r := testRunner(t)
	leaseTask(t, r, "old", task.Done, 0)
	h1 := startHook(t, r)
	older <- h1
	waitIdleHook(t, r)

	// The turn that ends spawned A and B, and a foreground wait still
	// holds the cursor.
	a := leaseTask(t, r, "A", task.Running, 0)
	leaseTask(t, r, "B", task.Running, 0)
	unlock, err := r.Store.LockCursor(state.CursorName("/repo"), "wait")
	if err != nil {
		t.Fatal(err)
	}
	h2 := startHook(t, r)
	if reason := receive(t, "the older hook", h1.reason); reason != "handed-over" {
		t.Fatalf("older hook: %s", reason)
	}
	// The newer hook keeps the lease while the wait holds the cursor.
	time.Sleep(10 * autoarmIdlePoll)
	unlock()
	finishTask(t, r, a)
	if reason := receive(t, "the newer hook", h2.reason); reason != "wake-requested" || !strings.Contains(h2.stderr.String(), a.ID+" done") {
		t.Fatalf("newer hook: %s, %q", reason, h2.stderr.String())
	}
	// No hook is left to hold the cursor the wake asks the main to fetch.
	fetchOne(t, r, a)
}

func TestAutoarmNewerHookLeavesTheWakeOfTheOlderOneToTheFetch(t *testing.T) {
	// The older hook does not hand over at once; it wakes the main first.
	stubHandOver(t, func() bool { return true })
	r := testRunner(t)
	leaseTask(t, r, "old", task.Done, 0)
	h1 := startHook(t, r)
	waitIdleHook(t, r)
	a := leaseTask(t, r, "A", task.Running, 0)
	leaseTask(t, r, "B", task.Running, 0)
	h2 := startHook(t, r)
	time.Sleep(10 * autoarmIdlePoll) // the newer hook waits for the lease
	finishTask(t, r, a)
	if reason := receive(t, "the older hook", h1.reason); reason != "wake-requested" || !strings.Contains(h1.stderr.String(), a.ID+" done") {
		t.Fatalf("older hook: %s, %q", reason, h1.stderr.String())
	}
	// One wake, and the cursor stays free for its fetch although B runs.
	if reason := receive(t, "the newer hook", h2.reason); reason != "wake-pending" || h2.stderr.Len() != 0 {
		t.Fatalf("newer hook: %s, %q", reason, h2.stderr.String())
	}
	fetchOne(t, r, a)
}

func TestAutoarmHookThatCannotTakeOverLeavesTheOlderOneServing(t *testing.T) {
	stubHandOver(t, func() bool { return false })
	r := testRunner(t)
	leaseTask(t, r, "old", task.Done, 0)
	h1 := startHook(t, r)
	waitIdleHook(t, r)
	if reason := receive(t, "the newer hook", startHook(t, r).reason); reason != "locked" {
		t.Fatalf("newer hook: %s", reason)
	}
	// The older hook still watches: a runner started from a shell wakes it.
	x := leaseTask(t, r, "X", task.Running, 0)
	finishTask(t, r, x)
	if reason := receive(t, "the older hook", h1.reason); reason != "wake-requested" || !strings.Contains(h1.stderr.String(), x.ID+" done") {
		t.Fatalf("older hook: %s, %q", reason, h1.stderr.String())
	}
}

func TestAutoarmHandOverWhileTheLastTabCloses(t *testing.T) {
	older, release := make(chan *testHook, 1), make(chan struct{})
	stubHandOver(t, func() bool {
		h := <-older
		go func() { <-release; h.stop(errHandedOver) }()
		return true
	})
	r := testRunner(t)
	old := leaseTask(t, r, "old", task.Done, runner.GCAge-1500*time.Millisecond)
	h1 := startHook(t, r)
	older <- h1
	waitIdleHook(t, r)
	h2 := startHook(t, r)
	// A runner starts while the newer hook waits, and the last tab closes.
	x := leaseTask(t, r, "X", task.Running, 0)
	if err := r.Store.Append(state.Event{Task: x.ID, Owner: "/repo", Type: "started"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the last tab to close", func() bool { got, _ := r.Store.Get(old.ID); return got.Herdr.Closed })
	close(release)
	if reason := receive(t, "the older hook", h1.reason); reason != "handed-over" {
		t.Fatalf("older hook: %s", reason)
	}
	// The newer hook watches the runner instead of leaving with nothing due.
	time.Sleep(10 * autoarmIdlePoll)
	finishTask(t, r, x)
	if reason := receive(t, "the newer hook", h2.reason); reason != "wake-requested" || !strings.Contains(h2.stderr.String(), x.ID+" done") {
		t.Fatalf("newer hook: %s, %q", reason, h2.stderr.String())
	}
}

// TestAutoarmHookProcess is a Stop hook run as its own process by the
// tests below, on the state folder they name. Its command line ends in
// __autoarm, so a hook may signal it.
func TestAutoarmHookProcess(t *testing.T) {
	dir := os.Getenv("HRK_TEST_HOOK_STATE")
	if dir == "" {
		t.Skip("run by the hand-over tests")
	}
	autoarmIdlePoll = 20 * time.Millisecond
	r := testRunner(t)
	var err error
	if r.Store, err = state.Open(dir); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	fmt.Println("hook exit", autoarmHook(ctx, r, "/repo", &strings.Builder{}, nil, "", 0))
}

type hookProcess struct {
	cmd *exec.Cmd
	out strings.Builder
}

func startHookProcess(t *testing.T, r *runner.Runner) *hookProcess {
	t.Helper()
	p := &hookProcess{cmd: exec.Command(os.Args[0], "-test.run=^TestAutoarmHookProcess$", "-test.v", "--", "hook __autoarm")}
	p.cmd.Env = append(os.Environ(), "HRK_TEST_HOOK_STATE="+r.Store.Dir())
	p.cmd.Stdout, p.cmd.Stderr = &p.out, &p.out
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if p.cmd.ProcessState == nil {
			_ = p.cmd.Process.Kill()
			_ = p.cmd.Wait()
		}
	})
	return p
}

func TestAutoarmTakesTheLeaseOfAKilledHook(t *testing.T) {
	// The newer hook asks, but the older one gets no chance to answer.
	stubHandOver(t, func() bool { return true })
	r := testRunner(t)
	leaseTask(t, r, "old", task.Done, 0)
	h1 := startHookProcess(t, r)
	waitLease(t, r, h1.cmd.Process.Pid)
	h2 := startHook(t, r)
	if err := h1.cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = h1.cmd.Wait()
	waitLease(t, r, os.Getpid())
	x := leaseTask(t, r, "X", task.Running, 0)
	finishTask(t, r, x)
	if reason := receive(t, "the newer hook", h2.reason); reason != "wake-requested" || !strings.Contains(h2.stderr.String(), x.ID+" done") {
		t.Fatalf("newer hook: %s, %q", reason, h2.stderr.String())
	}
}

func TestAutoarmHandsOverAcrossProcessesAndSurvivesAKilledSuccessor(t *testing.T) {
	r := testRunner(t)
	leaseTask(t, r, "old", task.Done, 0)
	h1 := startHookProcess(t, r)
	waitLease(t, r, h1.cmd.Process.Pid)
	// The real signal: the older hook exits and the newer one takes over.
	h2 := startHookProcess(t, r)
	if err := h1.cmd.Wait(); err != nil || !strings.Contains(h1.out.String(), "hook exit handed-over") {
		t.Fatalf("older hook: %v, %q", err, h1.out.String())
	}
	waitLease(t, r, h2.cmd.Process.Pid)
	if err := h2.cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = h2.cmd.Wait()
	// The kernel freed the lease with the process: the next hook serves.
	stubHandOver(t, func() bool { t.Error("asked a dead hook to hand over"); return false })
	h3 := startHook(t, r)
	waitLease(t, r, os.Getpid())
	x := leaseTask(t, r, "X", task.Running, 0)
	finishTask(t, r, x)
	if reason := receive(t, "the next hook", h3.reason); reason != "wake-requested" || !strings.Contains(h3.stderr.String(), x.ID+" done") {
		t.Fatalf("next hook: %s, %q", reason, h3.stderr.String())
	}
}

func TestAutoarmIgnoresTheIdleLockOfAnEarlierVersion(t *testing.T) {
	stubHandOver(t, func() bool { t.Error("asked a hook of an earlier version"); return false })
	r := testRunner(t)
	leaseTask(t, r, "old", task.Done, 0)
	b := leaseTask(t, r, "B", task.Running, 0)
	// An idle hook of an earlier version holds the lock it took for GC and
	// answers no request to hand over.
	unlock, err := r.Store.LockCursor(state.CursorName("/repo")+"-gc", "gc")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	h := startHook(t, r)
	waitLease(t, r, os.Getpid())
	finishTask(t, r, b)
	if reason := receive(t, "the hook", h.reason); reason != "wake-requested" || !strings.Contains(h.stderr.String(), b.ID+" done") {
		t.Fatalf("hook: %s, %q", reason, h.stderr.String())
	}
}

func TestAutoarmLeavesTheWakeOfAnEarlierHookToTheFetch(t *testing.T) {
	stubHandOver(t, func() bool { return false })
	r := testRunner(t)
	if err := r.Store.InitCursor(state.CursorName("/repo")); err != nil {
		t.Fatal(err)
	}
	a := leaseTask(t, r, "A", task.Running, 0)
	leaseTask(t, r, "B", task.Running, 0)
	// A hook of an earlier version watches A and B with the cursor only.
	unlock, err := r.Store.LockCursor(state.CursorName("/repo"), autoarmHolder)
	if err != nil {
		t.Fatal(err)
	}
	h := startHook(t, r)
	waitLease(t, r, os.Getpid())
	time.Sleep(10 * autoarmIdlePoll) // the new hook finds the cursor held
	// The earlier hook wakes the main for A and exits.
	finishTask(t, r, a)
	end, err := r.Store.EventsEnd()
	if err != nil {
		t.Fatal(err)
	}
	if err := wait.MarkOffered(r.Store, wait.Options{Owner: "/repo"}, state.OfferedMark{Offset: end}); err != nil {
		t.Fatal(err)
	}
	unlock()
	if reason := receive(t, "the hook", h.reason); reason != "wake-pending" || h.stderr.Len() != 0 {
		t.Fatalf("hook: %s, %q", reason, h.stderr.String())
	}
	fetchOne(t, r, a)
}

func TestAutoarmComparesTheMarkWhenTheLeaseWasFree(t *testing.T) {
	stubHandOver(t, func() bool { t.Error("the lease was free"); return false })
	r := testRunner(t)
	a := leaseTask(t, r, "A", task.Running, 0)
	leaseTask(t, r, "B", task.Running, 0)
	// The older hook calls herdr only once it watches, after it read the
	// offer mark, and reads it again only after it woke the main.
	watching := make(chan struct{})
	var once sync.Once
	call := r.Herdr.Exec
	r.Herdr.Exec = func(ctx context.Context, bin string, args ...string) ([]byte, []byte, error) {
		once.Do(func() { close(watching) })
		return call(ctx, bin, args...)
	}
	h1 := startHook(t, r)
	select {
	case <-watching:
	case <-time.After(10 * time.Second):
		t.Fatal("the older hook does not watch")
	}
	// The newer hook's first read of the offer mark blocks on a FIFO until
	// the test writes it, after the older hook woke the main and left, and
	// so before the newer one tries the lease.
	offered := filepath.Join(r.Store.Dir(), "offered-"+state.CursorName("/repo"))
	if err := syscall.Mkfifo(offered, 0o600); err != nil {
		t.Fatal(err)
	}
	// The older hook's mark replaces the path; the link keeps the FIFO.
	fifoPath := filepath.Join(t.TempDir(), "fifo")
	if err := os.Link(offered, fifoPath); err != nil {
		t.Fatal(err)
	}
	opened := make(chan *os.File, 1)
	go func() {
		f, _ := os.OpenFile(fifoPath, os.O_WRONLY, 0) // returns once a reader opens it
		opened <- f
	}()
	h2 := startHook(t, r)
	var fifo *os.File
	// Before the hooks are joined: release every open and read of the FIFO,
	// which cancelling a hook cannot.
	t.Cleanup(func() {
		reader, err := os.OpenFile(fifoPath, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = reader.Close() }()
		if fifo == nil {
			fifo = <-opened
		}
		if fifo != nil {
			_ = fifo.Close()
		}
		if w, err := os.OpenFile(fifoPath, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = w.Close()
		}
	})
	select {
	case fifo = <-opened:
	case <-time.After(10 * time.Second):
		t.Fatal("the newer hook does not read the offer mark")
	}
	if fifo == nil {
		t.Fatal("cannot open the FIFO")
	}
	finishTask(t, r, a)
	if reason := receive(t, "the older hook", h1.reason); reason != "wake-requested" {
		t.Fatalf("older hook: %s", reason)
	}
	if _, err := fifo.WriteString("{\"offset\":0}\n"); err != nil {
		t.Fatal(err)
	}
	if err := fifo.Close(); err != nil {
		t.Fatal(err)
	}
	if reason := receive(t, "the newer hook", h2.reason); reason != "wake-pending" || h2.stderr.Len() != 0 {
		t.Fatalf("newer hook: %s, %q", reason, h2.stderr.String())
	}
	fetchOne(t, r, a)
}

func TestAutoarmTakesTheLeaseWhenTheAskedHookIsGone(t *testing.T) {
	r := testRunner(t)
	leaseTask(t, r, "old", task.Done, 0)
	b := leaseTask(t, r, "B", task.Running, 0)
	h1 := startHookProcess(t, r)
	waitLease(t, r, h1.cmd.Process.Pid)
	pid := h1.cmd.Process.Pid
	// The older hook dies between the lock try and the check of its process,
	// which then reads as a zombie while its other threads still hold the
	// lease for some milliseconds; signalHook gives up on it the same way.
	stubHandOver(t, func() bool {
		_ = h1.cmd.Process.Kill()
		waitUntil(t, "the killed hook", func() bool { return processGone(pid) })
		return false
	})
	h2 := startHook(t, r)
	waitLease(t, r, os.Getpid())
	finishTask(t, r, b)
	if reason := receive(t, "the newer hook", h2.reason); reason != "wake-requested" || !strings.Contains(h2.stderr.String(), b.ID+" done") {
		t.Fatalf("newer hook: %s, %q", reason, h2.stderr.String())
	}
}

func TestAutoarmWaitsForAHookThatAnswersLate(t *testing.T) {
	r := testRunner(t)
	leaseTask(t, r, "old", task.Done, 0)
	b := leaseTask(t, r, "B", task.Running, 0)
	h1 := startHookProcess(t, r)
	waitLease(t, r, h1.cmd.Process.Pid)
	if err := h1.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	stubHandOver(t, func() bool { return signalHook(t.Context(), h1.cmd.Process.Pid, syscall.SIGUSR2) })
	h2 := startHook(t, r)
	time.Sleep(500 * time.Millisecond)
	select {
	case reason := <-h2.reason:
		t.Fatalf("newer hook gave up: %s", reason)
	default:
	}
	if err := h1.cmd.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	if err := h1.cmd.Wait(); err != nil || !strings.Contains(h1.out.String(), "hook exit handed-over") {
		t.Fatalf("older hook: %v, %q", err, h1.out.String())
	}
	waitLease(t, r, os.Getpid())
	finishTask(t, r, b)
	if reason := receive(t, "the newer hook", h2.reason); reason != "wake-requested" || !strings.Contains(h2.stderr.String(), b.ID+" done") {
		t.Fatalf("newer hook: %s, %q", reason, h2.stderr.String())
	}
}

func TestAutoarmLogsAHandOverDuringGC(t *testing.T) {
	stubHandOver(t, func() bool { return true })
	r := testRunner(t)
	closing := make(chan struct{}, 1)
	r.Herdr = &herdr.Client{Bin: "herdr", Exec: func(ctx context.Context, _ string, _ ...string) ([]byte, []byte, error) {
		select {
		case closing <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, nil, ctx.Err()
	}}
	leaseTask(t, r, "old", task.Done, 2*runner.GCAge)
	h := startHook(t, r)
	<-closing // GC is closing the old runner
	h.stop(errHandedOver)
	if reason := receive(t, "the hook", h.reason); reason != "handed-over" {
		t.Fatalf("hook: %s", reason)
	}
}

// waitSignalPending waits until sig is pending for the stopped process pid.
func waitSignalPending(t *testing.T, pid int, sig syscall.Signal) {
	t.Helper()
	bit := uint64(1) << (sig - 1)
	waitUntil(t, "a pending "+sig.String(), func() bool {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
		if err != nil {
			return false
		}
		for _, line := range strings.Split(string(data), "\n") {
			name, value, _ := strings.Cut(line, ":")
			if name != "SigPnd" && name != "ShdPnd" {
				continue
			}
			if mask, err := strconv.ParseUint(strings.TrimSpace(value), 16, 64); err == nil && mask&bit != 0 {
				return true
			}
		}
		return false
	})
}

// exitOf waits for the hook process p and returns its output.
func exitOf(t *testing.T, p *hookProcess) string {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("hook process: %v, %q", err, p.out.String())
		}
	case <-time.After(10 * time.Second):
		_ = p.cmd.Process.Kill()
		<-done
		t.Fatalf("hook process did not exit: %q", p.out.String())
	}
	return p.out.String()
}

// askedThenAlone leaves a stopped hook process serving /repo with A
// running, asks it to hand over through ask, and resumes it once the
// request is pending.
func askedThenAlone(t *testing.T, ask func(r *runner.Runner, pid int)) (*hookProcess, *runner.Runner, *task.Task) {
	t.Helper()
	r := testRunner(t)
	leaseTask(t, r, "old", task.Done, 0)
	a := leaseTask(t, r, "A", task.Running, 0)
	h1 := startHookProcess(t, r)
	waitLease(t, r, h1.cmd.Process.Pid)
	if err := h1.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	ask(r, h1.cmd.Process.Pid)
	waitSignalPending(t, h1.cmd.Process.Pid, syscall.SIGUSR2)
	return h1, r, a
}

func TestAutoarmServesOnWhenTheHookThatAskedDies(t *testing.T) {
	var h2 *hookProcess
	h1, r, a := askedThenAlone(t, func(r *runner.Runner, _ int) { h2 = startHookProcess(t, r) })
	if err := h2.cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = h2.cmd.Wait()
	if err := h1.cmd.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	// Nobody took the lease, so the asked hook still serves and wakes.
	waitLease(t, r, h1.cmd.Process.Pid)
	time.Sleep(2 * autoarmHandOverGrace)
	finishTask(t, r, a)
	if out := exitOf(t, h1); !strings.Contains(out, "hook exit wake-requested") {
		t.Fatalf("asked hook: %q", out)
	}
}

func TestAutoarmServesOnWhenTheHookThatAskedGivesUp(t *testing.T) {
	stubHandOver(t, func() bool { return false })
	var asker *testHook
	h1, r, a := askedThenAlone(t, func(r *runner.Runner, pid int) {
		handOverAutoarm = func(ctx context.Context, _ int) bool { return signalHook(ctx, pid, syscall.SIGUSR2) }
		asker = startHook(t, r)
	})
	// The asking hook times out once its request is pending.
	asker.stop(context.DeadlineExceeded)
	if reason := receive(t, "the asking hook", asker.reason); reason != "timeout" {
		t.Fatalf("asking hook: %s", reason)
	}
	if err := h1.cmd.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	waitLease(t, r, h1.cmd.Process.Pid)
	time.Sleep(2 * autoarmHandOverGrace)
	finishTask(t, r, a)
	if out := exitOf(t, h1); !strings.Contains(out, "hook exit wake-requested") {
		t.Fatalf("asked hook: %q", out)
	}
}
