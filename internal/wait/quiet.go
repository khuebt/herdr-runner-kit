package wait

import (
	"slices"

	"github.com/khuebt/herdr-runner-kit/internal/config"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
)

// TakeQuiet hands the quiet news that waits for the main session of o to
// publish, for attaching it to the user's next message. It takes nothing
// while any actionable news waits, since that news wakes the main session
// and brings the quiet lines with it, nor under wakeOn: all, where quiet
// news wakes on its own.
//
// The lines come from the saved cursor, where a wait that holds quiet news
// back leaves it. The cursor moves past them only after publish returned, so
// news that could not be published stays for the next wait. A delivery is
// recorded as a woke event, as a wake is. A wait that holds the cursor lock
// makes TakeQuiet return a *state.HeldError, but only when quiet news is
// waiting, so the caller can free the lock for it. News up to o.Shown counts
// as seen: it neither blocks the quiet lines after it nor is published, and
// the cursor moves past it with them.
func TakeQuiet(r *runner.Runner, o Options, publish func([]string) error) ([]string, error) {
	o = waitOptions(o)
	if _, _, found, err := pendingQuiet(r, o); err != nil || !found {
		return nil, err
	}
	unlock, err := r.Store.LockCursor(o.Cursor, o.Holder)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := legacyDeliveryAllowed(r.Store, o); err != nil {
		return nil, err
	}
	// Another wait may have moved the cursor before this one took the lock.
	news, next, found, err := pendingQuiet(r, o)
	if err != nil || !found {
		return nil, err
	}
	lines := newsLines(r, news)
	if err := publish(lines); err != nil {
		return nil, err
	}
	if err := r.Store.SaveCursor(o.Cursor, next); err != nil {
		return nil, err
	}
	// Like a wake: events --task and the report-to-wake timing see it.
	recordWake(r.Store, o.Owner, news)
	return lines, nil
}

// pendingQuiet reads the news after the saved cursor of o. found is true
// when there is some and all of it is quiet; next is where it ends.
func pendingQuiet(r *runner.Runner, o Options) (news []state.Event, next int64, found bool, err error) {
	if o.AllNews || len(o.Tasks) > 0 || r.Config.WakeOn == config.WakeAll {
		return nil, 0, false, nil
	}
	cursor, ok, err := r.Store.Cursor(o.Cursor)
	if err != nil || !ok {
		return nil, 0, false, err
	}
	if o.Shown > cursor {
		// The main session saw the news up to Shown in a wake; it must not
		// hold back the quiet lines after it.
		if end, err := r.Store.EventsEnd(); err != nil {
			return nil, 0, false, err
		} else if o.Shown <= end {
			cursor = o.Shown
		}
	}
	news, next, err = readNews(r.Store, cursor, o)
	if err != nil || len(news) == 0 || slices.ContainsFunc(news, func(ev state.Event) bool { return !ev.Quiet }) {
		return nil, 0, false, err
	}
	return news, next, true, nil
}
