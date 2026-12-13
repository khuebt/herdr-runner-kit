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
// waiting, so the caller can free the lock for it.
//
// News up to o.Shown, which the main session may have seen in a wake, does
// not hold back the quiet lines after it. A wake it may have seen is not one
// it acted on, and the cursor moves past that news with the quiet lines, so
// the actionable lines among it are published too, each starting with
// NeedsActionMark, and named by the woke event. The main session may see such
// a line twice; it must not lose it.
func TakeQuiet(r *runner.Runner, o Options, publish func([]string) error) ([]string, error) {
	o = waitOptions(o)
	if _, _, _, found, err := pendingQuiet(r, o); err != nil || !found {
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
	news, skipped, next, found, err := pendingQuiet(r, o)
	if err != nil || !found {
		return nil, err
	}
	lines := newsLines(r, news)
	for i, ev := range news[:skipped] {
		if !ev.Quiet {
			lines[i] = NeedsActionMark + lines[i]
		}
	}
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

// NeedsActionMark starts a line TakeQuiet publishes for news that wakes the
// main session, which an offered wake may not have brought to its attention.
const NeedsActionMark = "needs action: "

// pendingQuiet reads the news after the saved cursor of o. found is true
// when there is some after o.Shown and all of it is quiet; news holds
// everything from the cursor, of which the first skipped events lie before
// o.Shown, and next is where it ends.
func pendingQuiet(r *runner.Runner, o Options) (news []state.Event, skipped int, next int64, found bool, err error) {
	if o.AllNews || len(o.Tasks) > 0 || r.Config.WakeOn == config.WakeAll {
		return nil, 0, 0, false, nil
	}
	cursor, ok, err := r.Store.Cursor(o.Cursor)
	if err != nil || !ok {
		return nil, 0, 0, false, err
	}
	news, next, err = readNews(r.Store, cursor, o)
	if err != nil || len(news) == 0 {
		return nil, 0, 0, false, err
	}
	rest := news
	if o.Shown > cursor {
		end, err := r.Store.EventsEnd()
		if err != nil {
			return nil, 0, 0, false, err
		}
		if o.Shown <= end {
			// The news after Shown is the tail of the news after the cursor,
			// since both reads filter alike.
			if rest, _, err = readNews(r.Store, o.Shown, o); err != nil {
				return nil, 0, 0, false, err
			}
		}
	}
	if len(rest) == 0 || slices.ContainsFunc(rest, func(ev state.Event) bool { return !ev.Quiet }) {
		return nil, 0, 0, false, nil
	}
	return news, len(news) - len(rest), next, true, nil
}
