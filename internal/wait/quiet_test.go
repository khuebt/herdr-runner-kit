package wait

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/config"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// takeQuiet runs TakeQuiet and returns what it published.
func takeQuiet(t *testing.T, r *runner.Runner) (published [][]string, lines []string, err error) {
	t.Helper()
	lines, err = TakeQuiet(r, Options{Owner: owner, Holder: "prompt"}, func(l []string) error {
		published = append(published, l)
		return nil
	})
	return published, lines, err
}

func cursorOf(t *testing.T, r *runner.Runner) int64 {
	t.Helper()
	off, ok, err := r.Store.Cursor(state.CursorName(owner))
	if err != nil || !ok {
		t.Fatalf("cursor: %d %v %v", off, ok, err)
	}
	return off
}

func TestTakeQuietPublishesQuietNewsOnceAndMovesTheCursor(t *testing.T) {
	r, _ := newTestRunner(t)
	first, _ := chain(t, r)
	if err := r.Store.InitCursor(state.CursorName(owner)); err != nil {
		t.Fatal(err)
	}
	report(t, r, first.ID, "step one")
	quiet(t, r, first.ID, "cleanable")

	end, _ := r.Store.EventsEnd()
	published, lines, err := takeQuiet(t, r)
	if err != nil || len(published) != 1 {
		t.Fatalf("published %q, err %v", published, err)
	}
	prefixes(t, lines, first.ID+" done", first.ID+" cleanable")
	prefixes(t, published[0], first.ID+" done", first.ID+" cleanable")
	if got := cursorOf(t, r); got != end {
		t.Errorf("cursor = %d, want the log end %d before the woke event", got, end)
	}

	// A delivery is recorded as a wake that names the task once.
	events, _, err := r.Store.ReadEventsSince(0)
	if err != nil {
		t.Fatal(err)
	}
	var woke []state.Event
	for _, ev := range events {
		if ev.Type == "woke" {
			woke = append(woke, ev)
		}
	}
	if len(woke) != 1 || woke[0].Owner != owner || woke[0].Summary != first.ID {
		t.Errorf("woke events = %+v, want one for %s", woke, first.ID)
	}

	// The same news never comes twice, from this or from a wait.
	if published, lines, err := takeQuiet(t, r); err != nil || len(published) != 0 || lines != nil {
		t.Errorf("second take: %q %q %v", published, lines, err)
	}
	if got := get(t, start(r, Options{Owner: owner, Timeout: 300 * time.Millisecond, FlushOnTimeout: true})); !got.res.TimedOut || got.err != nil {
		t.Errorf("a wait found the news again: %+v %v", got.res, got.err)
	}
}

func TestTakeQuietStaysSilentWithoutQuietNews(t *testing.T) {
	r, _ := newTestRunner(t)
	a := addTask(t, r, task.Running, owner)
	// No cursor yet: this main never waited, so there is nothing to attach.
	if published, _, err := takeQuiet(t, r); err != nil || len(published) != 0 {
		t.Fatalf("no cursor: %q %v", published, err)
	}
	if _, ok, _ := r.Store.Cursor(state.CursorName(owner)); ok {
		t.Fatal("a take created a cursor")
	}
	if err := r.Store.InitCursor(state.CursorName(owner)); err != nil {
		t.Fatal(err)
	}
	before := cursorOf(t, r)
	// Progress events are no news.
	if err := r.Store.Append(state.Event{Task: a.ID, Owner: owner, Type: "started"}); err != nil {
		t.Fatal(err)
	}
	// Another owner's quiet news is not ours.
	if err := r.Store.Append(state.Event{Task: "t99", Owner: "/elsewhere", Type: "stopped", Quiet: true}); err != nil {
		t.Fatal(err)
	}
	if published, _, err := takeQuiet(t, r); err != nil || len(published) != 0 {
		t.Fatalf("no news: %q %v", published, err)
	}
	if got := cursorOf(t, r); got != before {
		t.Errorf("cursor moved from %d to %d without news", before, got)
	}
}

func TestTakeQuietLeavesActionableNewsToTheWake(t *testing.T) {
	r, _ := newTestRunner(t)
	a := addTask(t, r, task.Running, owner)
	b := addTask(t, r, task.Running, owner)
	if err := r.Store.InitCursor(state.CursorName(owner)); err != nil {
		t.Fatal(err)
	}
	before := cursorOf(t, r)
	quiet(t, r, a.ID, "stopped")
	if _, err := r.Report(b.ID, runner.ReportOptions{Status: task.Failed, Summary: "broke"}); err != nil {
		t.Fatal(err)
	}
	if published, _, err := takeQuiet(t, r); err != nil || len(published) != 0 {
		t.Fatalf("published beside actionable news: %q %v", published, err)
	}
	if got := cursorOf(t, r); got != before {
		t.Errorf("cursor moved to %d", got)
	}
	// The wake still brings both lines.
	got := get(t, start(r, Options{Owner: owner, Window: time.Millisecond}))
	prefixes(t, got.res.Lines, a.ID+" stopped", b.ID+" failed")
}

func TestTakeQuietKeepsNewsItCouldNotPublish(t *testing.T) {
	r, _ := newTestRunner(t)
	a := addTask(t, r, task.Running, owner)
	if err := r.Store.InitCursor(state.CursorName(owner)); err != nil {
		t.Fatal(err)
	}
	before := cursorOf(t, r)
	quiet(t, r, a.ID, "cleanable")
	broken := errors.New("stdout closed")
	if _, err := TakeQuiet(r, Options{Owner: owner}, func([]string) error { return broken }); !errors.Is(err, broken) {
		t.Fatalf("err = %v", err)
	}
	if got := cursorOf(t, r); got != before {
		t.Fatalf("cursor moved to %d although nothing was published", got)
	}
	if published, _, err := takeQuiet(t, r); err != nil || len(published) != 1 {
		t.Fatalf("retry: %q %v", published, err)
	}
}

func TestTakeQuietNamesTheHolderOnlyWhenQuietNewsWaits(t *testing.T) {
	r, _ := newTestRunner(t)
	a := addTask(t, r, task.Running, owner)
	if err := r.Store.InitCursor(state.CursorName(owner)); err != nil {
		t.Fatal(err)
	}
	unlock, err := r.Store.LockCursor(state.CursorName(owner), "hook")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if published, _, err := takeQuiet(t, r); err != nil || len(published) != 0 {
		t.Fatalf("nothing waits, yet: %q %v", published, err)
	}
	quiet(t, r, a.ID, "cleanable")
	var held *state.HeldError
	if _, _, err := takeQuiet(t, r); !errors.As(err, &held) || held.Holder != "hook" {
		t.Fatalf("err = %v", err)
	}
}

func TestTakeQuietFollowsWakeOn(t *testing.T) {
	r, _ := newTestRunner(t)
	a := addTask(t, r, task.Running, owner)
	r.Config.WakeOn = config.WakeAll
	if err := r.Store.InitCursor(state.CursorName(owner)); err != nil {
		t.Fatal(err)
	}
	quiet(t, r, a.ID, "cleanable")
	// Quiet news wakes by itself under wakeOn: all, so it is not attached.
	if published, _, err := takeQuiet(t, r); err != nil || len(published) != 0 {
		t.Fatalf("published under wakeOn all: %q %v", published, err)
	}
}

func TestTakeQuietTakesNewsAWaitHeldBack(t *testing.T) {
	r, _ := newTestRunner(t)
	first, next := chain(t, r)
	if err := r.Store.InitCursor(state.CursorName(owner)); err != nil {
		t.Fatal(err)
	}
	report(t, r, first.ID, "step one")
	// A hook wait holds the quiet done back and leaves the cursor before it.
	if got := get(t, start(r, Options{Owner: owner, Holder: "hook", Timeout: 300 * time.Millisecond})); !got.res.TimedOut {
		t.Fatalf("hook wait = %+v %v", got.res, got.err)
	}
	setRunning(t, r, next.ID)
	published, _, err := takeQuiet(t, r)
	if err != nil || len(published) != 1 {
		t.Fatalf("published %q, err %v", published, err)
	}
	prefixes(t, published[0], first.ID+" done")
	if got := get(t, start(r, Options{Owner: owner, Timeout: 300 * time.Millisecond, FlushOnTimeout: true})); !got.res.TimedOut {
		t.Fatalf("a wait delivered it again: %+v %v", got.res, got.err)
	}
}

// The wake offered an actionable line and the main session took it in without
// fetching. Quiet news that follows it must not wait behind it.
func TestTakeQuietSkipsNewsTheMainAlreadySawInAWake(t *testing.T) {
	r, _ := newTestRunner(t)
	a := addTask(t, r, task.Running, owner)
	b := addTask(t, r, task.Running, owner)
	o := Options{Owner: owner, Holder: "hook", Window: time.Millisecond, Timeout: 300 * time.Millisecond}
	if err := r.Store.InitCursor(state.CursorName(owner)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Report(b.ID, runner.ReportOptions{Status: task.Failed, Summary: "broke"}); err != nil {
		t.Fatal(err)
	}
	offer, err := Offer(context.Background(), r, o)
	if err != nil || len(offer.Lines) != 1 {
		t.Fatalf("offer %+v %v", offer, err)
	}
	if err := MarkOffered(r.Store, o, state.OfferedMark{Offset: offer.OfferedTo}); err != nil {
		t.Fatal(err)
	}
	quiet(t, r, a.ID, "cleanable")

	// Without the wake shown, the failed line still blocks the quiet one.
	if published, lines, err := takeQuiet(t, r); err != nil || len(published) != 0 || lines != nil {
		t.Fatalf("unseen wake: %q %q %v", published, lines, err)
	}
	take := func(shown int64) ([]string, error) {
		return TakeQuiet(r, Options{Owner: owner, Holder: "prompt", Shown: shown}, func([]string) error { return nil })
	}
	end := mustEnd(t, r)
	lines, err := take(offer.OfferedTo)
	if err != nil {
		t.Fatal(err)
	}
	// The offered line goes past the cursor with the quiet one, so it is
	// published too, marked as news to act on.
	prefixes(t, lines, NeedsActionMark+b.ID+" failed", a.ID+" cleanable")
	if got := cursorOf(t, r); got != end {
		t.Errorf("cursor = %d, want the log end %d before the woke event: past the offered line too", got, end)
	}
	events, _, err := r.Store.ReadEventsSince(0)
	if err != nil {
		t.Fatal(err)
	}
	var woke []string
	for _, ev := range events {
		if ev.Type == "woke" {
			woke = append(woke, ev.Summary)
		}
	}
	if len(woke) != 1 || woke[0] != b.ID+","+a.ID {
		t.Errorf("woke events = %q, want one naming %s and %s", woke, b.ID, a.ID)
	}
	if lines, err := take(offer.OfferedTo); err != nil || lines != nil {
		t.Errorf("second take: %q %v", lines, err)
	}

	// Actionable news after the shown part still belongs to the next wake.
	quiet(t, r, a.ID, "stopped")
	if _, err := r.Report(a.ID, runner.ReportOptions{Status: task.Failed, Summary: "too"}); err != nil {
		t.Fatal(err)
	}
	if lines, err := take(offer.OfferedTo); err != nil || lines != nil {
		t.Errorf("news that wakes was taken: %q %v", lines, err)
	}
}

func mustEnd(t *testing.T, r *runner.Runner) int64 {
	t.Helper()
	end, err := r.Store.EventsEnd()
	if err != nil {
		t.Fatal(err)
	}
	return end
}

// News that arrives while TakeQuiet publishes lies past what it read: it is
// neither printed unmarked nor passed by the cursor.
func TestTakeQuietLeavesNewsThatArrivesWhilePublishing(t *testing.T) {
	r, _ := newTestRunner(t)
	a := addTask(t, r, task.Running, owner)
	b := addTask(t, r, task.Running, owner)
	if err := r.Store.InitCursor(state.CursorName(owner)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Report(b.ID, runner.ReportOptions{Status: task.Failed, Summary: "broke"}); err != nil {
		t.Fatal(err)
	}
	shown := mustEnd(t, r)
	quiet(t, r, a.ID, "cleanable")
	var published []string
	lines, err := TakeQuiet(r, Options{Owner: owner, Holder: "prompt", Shown: shown}, func(l []string) error {
		published = l
		// A runner reports in the middle of the delivery.
		if _, err := r.Report(a.ID, runner.ReportOptions{Status: task.Failed, Summary: "late"}); err != nil {
			t.Fatal(err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	prefixes(t, published, NeedsActionMark+b.ID+" failed", a.ID+" cleanable")
	prefixes(t, lines, NeedsActionMark+b.ID+" failed", a.ID+" cleanable")
	// The late line waits for the next wake: it blocks further quiet takes.
	if again, err := TakeQuiet(r, Options{Owner: owner, Holder: "prompt", Shown: shown}, func([]string) error { return nil }); err != nil || again != nil {
		t.Errorf("late actionable news was taken: %q %v", again, err)
	}
	got := get(t, start(r, Options{Owner: owner, Window: time.Millisecond, Timeout: time.Second}))
	prefixes(t, got.res.Lines, a.ID+" failed")
}
