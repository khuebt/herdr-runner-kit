package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/fsutil"
	"github.com/khuebt/herdr-runner-kit/internal/harness"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// progressEvery is how often WatchProgress samples a working agent. A
// variable so tests can shorten it.
var progressEvery = time.Minute

// Progress check thresholds.
const (
	// minSamples is how many samples with no progress the ladder needs
	// before it acts, so one slow sample never escalates.
	minSamples = 3
	// retryEscalation is how many stallAfter periods of visible retrying
	// pass before a single stalled line says so.
	retryEscalation = 3
	// interruptSettle is how long an interrupted agent may take to stop.
	interruptSettle = 10 * time.Second
	// progressScreenLines is how much of the pane a sample reads.
	progressScreenLines = 40
	// Background work may legitimately outlive several idle periods, but
	// even a stale hook or frozen counter must eventually surface.
	backgroundWaitLimit = 4 * time.Hour
)

// Ladder steps, each taken once per stall.
const (
	stepNone = iota
	stepNudged
	stepInterrupted
	stepStalled
)

// progressState is what the progress check remembers between samples, in
// tasks/<id>/progress.json. It lives outside task.json so that sampling never
// moves the task's UpdatedAt. The file also holds the context state, which
// outlives each stall.
type progressState struct {
	contextState
	Fingerprint string    `json:"fingerprint"`
	Revision    int       `json:"revision"`
	Seq         int       `json:"seq"`
	UpdatedAt   time.Time `json:"updatedAt"` // the task's, when last sampled
	Since       time.Time `json:"since"`     // last progress, or the last step
	Began       time.Time `json:"began,omitzero"`
	Samples     int       `json:"samples"`
	Step        int       `json:"step"`
	StepAt      time.Time `json:"stepAt,omitzero"` // when the last step was taken
	RetrySince  time.Time `json:"retrySince,omitzero"`
	RetryNoted  bool      `json:"retryNoted,omitempty"`
	// IdleSince is when the agent was first seen idle at its prompt since
	// it last worked or the task last changed.
	IdleSince        time.Time `json:"idleSince,omitzero"`
	BackgroundSince  time.Time `json:"backgroundSince,omitzero"`
	BackgroundWarned bool      `json:"backgroundWarned,omitempty"`
	// LimitNoted is set once usage-limit news went out for the agent's
	// screen, so a limited runner that stays put is not reported every tick.
	LimitNoted bool `json:"limitNoted,omitempty"`
}

// WatchProgress samples a running task's agent once per progressEvery
// while ctx lasts, and climbs the stall ladder when a working agent shows no
// progress for stallAfter: first a queued nudge, then an interrupt and a
// resume prompt, then stalled news with the runner left open. An agent idle
// at its prompt without a report is handled by checkIdle. It returns when
// the task finishes or its runner closes.
func (r *Runner) WatchProgress(ctx context.Context, id string) {
	if r.Config.StallAfter <= 0 {
		return
	}
	for sleepCtx(ctx, progressEvery) {
		t, err := r.Store.Get(id)
		if err != nil || t.Status.Terminal() || t.Herdr.PaneID == "" || t.Herdr.Closed {
			return
		}
		r.checkProgress(ctx, t, time.Now())
	}
}

// checkProgress takes one sample of t's agent at now and acts on it. Two
// watchers of one task take turns under the task's progress lock, so each
// step happens once.
func (r *Runner) checkProgress(ctx context.Context, t *task.Task, now time.Time) {
	if seen := r.sampleProgress(ctx, t, now); seen != nil {
		// Outside the progress lock, which a switch takes itself.
		_ = r.switchAgent(seen, false)
	}
}

// sampleProgress is checkProgress under the progress lock. It returns the
// task when its agent shows a usage limit and a fallback is left to switch
// to, which the caller does once the lock is free.
func (r *Runner) sampleProgress(ctx context.Context, t *task.Task, now time.Time) (switchT *task.Task) {
	adapter, ok := adapterOf(t)
	if !ok {
		return nil
	}
	unlock, err := r.Store.LockFile(t.ID, "progress.lock")
	if err != nil {
		return nil
	}
	defer unlock()
	if t, err = r.Store.Get(t.ID); err != nil {
		return nil
	}
	st := r.loadProgress(t.ID)
	if !st.UpdatedAt.Equal(t.UpdatedAt) {
		// A report, send, answer or turn end: the runner moved on.
		st = progressState{contextState: st.contextState, UpdatedAt: t.UpdatedAt, Since: now}
	}
	a, err := r.Herdr.AgentGet(ctx, t.Herdr.PaneID)
	if t.Status != task.Running || t.Stalled || err != nil || a.Status != "working" {
		// Not working: nothing can hang, and the next working stretch is
		// measured from here.
		st.Since, st.Samples, st.RetrySince, st.RetryNoted = now, 0, time.Time{}, false
		if t.Status == task.Running && !t.Stalled && err == nil && (a.Status == "idle" || a.Status == "done") {
			switchT = r.checkIdle(ctx, t, adapter, &st, now)
		} else if err == nil || t.Status != task.Running || t.Stalled {
			st.IdleSince, st.BackgroundSince, st.BackgroundWarned = time.Time{}, time.Time{}, false
			st.LimitNoted = false
		}
		r.saveProgress(t.ID, st)
		return switchT
	}
	st.IdleSince, st.BackgroundSince, st.BackgroundWarned = time.Time{}, time.Time{}, false
	if r.Store.HeavyWaiting(t.ID) {
		// Queued for a heavy command slot: the wait is someone else's
		// command, so it never nudges or interrupts this runner.
		st.Since, st.Samples = now, 0
		r.saveProgress(t.ID, st)
		return switchT
	}
	screen, err := r.Herdr.PaneRead(ctx, t.Herdr.PaneID, progressScreenLines)
	if err != nil {
		return nil
	}
	sum := sha256.Sum256([]byte(adapter.ProgressText(screen)))
	fp := hex.EncodeToString(sum[:])
	if fp != st.Fingerprint || a.Revision != st.Revision || a.StateChangeSeq != st.Seq {
		st.Since, st.Samples = now, 0
	}
	st.Fingerprint, st.Revision, st.Seq = fp, a.Revision, a.StateChangeSeq
	st.Samples++
	stallAfter := r.Config.StallAfter
	if adapter.ShowsRetry(screen) {
		// Retrying is progress of a kind: it never escalates, but a long
		// run of it is worth one line.
		st.Since, st.Samples = now, 0
		if st.RetrySince.IsZero() {
			st.RetrySince = now
		}
		if span := now.Sub(st.RetrySince); !st.RetryNoted && span >= retryEscalation*stallAfter {
			st.RetryNoted = true
			r.emitStall(t, fmt.Sprintf("retrying for %d min; the runner is left open", int(span.Minutes())))
		}
		r.saveProgress(t.ID, st)
		return switchT
	}
	st.RetrySince, st.RetryNoted = time.Time{}, false
	if st.Samples >= minSamples && now.Sub(st.Since) >= stallAfter {
		// A reply to a step, such as the agent saying what it waits for,
		// does not undo it, but work for a whole stallAfter after it does:
		// this is a new stall, which starts with a nudge again.
		if st.Step == stepNone || st.Since.Sub(st.StepAt) >= stallAfter {
			st.Step, st.Began = stepNone, st.Since
		}
		limited := false
		if st.Step == stepNone {
			// An agent out of usage cannot act on a nudge.
			limited, switchT = r.limitedInstead(ctx, t, &st)
		}
		if limited {
			st.Since, st.Samples = now, 0
		} else if st.Step < stepStalled {
			st.Step++
			r.climb(ctx, t, st.Step, now.Sub(st.Began))
			st.Since, st.Samples, st.StepAt = now, 0, now
		}
	}
	r.saveProgress(t.ID, st)
	return switchT
}

// climb takes one step of the stall ladder for t, which has shown no
// progress for idle.
func (r *Runner) climb(ctx context.Context, t *task.Task, step int, idle time.Duration) {
	minutes := int(idle.Minutes())
	pane := t.Herdr.PaneID
	switch step {
	case stepNudged:
		// Queued, never waited on: the agent reads it after its current step.
		text := fmt.Sprintf("No visible progress for %d minutes. If a command or network call is hanging, stop it and continue; otherwise say what you are waiting for.", minutes)
		if err := r.typePrompt(ctx, t, pane, text); err != nil {
			return
		}
		r.emit(t, "nudged", fmt.Sprintf("no visible progress for %d min; nudged", minutes), "")
	case stepInterrupted:
		before := t.Unreported
		_ = r.Herdr.AgentSendKeys(ctx, pane, "esc")
		if status, err := r.Herdr.AgentWait(ctx, pane, interruptSettle, "idle", "done"); err != nil || status == "working" {
			_ = r.Herdr.AgentSendKeys(ctx, pane, "ctrl+c") // once: two would quit the agent
		}
		summary := fmt.Sprintf("no visible progress for %d min after a nudge; interrupted", minutes)
		if cur, err := r.Store.Get(t.ID); err == nil && cur.Unreported == before {
			text := fmt.Sprintf("You were interrupted after %d minutes without visible progress. Continue the task; run a command that may hang with a timeout, or skip it and say so in your report.", minutes)
			if r.typePrompt(ctx, t, pane, text) == nil {
				summary += " and resumed"
			}
		}
		r.emit(t, "interrupted", summary, "")
	case stepStalled:
		r.emitStall(t, fmt.Sprintf("no progress for %d min after a nudge and an interrupt; the runner is left open", minutes))
	}
}

// checkIdle nudges an idle runner without a report. Background work is
// informational until it disappears or reaches the hard watchdog limit.
func (r *Runner) checkIdle(ctx context.Context, t *task.Task, adapter harness.Adapter, st *progressState, now time.Time) (switchT *task.Task) {
	if st.IdleSince.IsZero() {
		st.IdleSince = now
	}
	idle, bound := now.Sub(st.IdleSince), r.Config.StallAfter
	if idle < bound || t.PendingDone != nil {
		return nil
	}
	if limited, sw := r.limitedInstead(ctx, t, st); limited {
		return sw
	}
	background, err := r.idleInBackground(ctx, t, adapter)
	if err != nil {
		if st.BackgroundSince.IsZero() {
			return nil
		}
		background = true // an unreadable screen is not evidence the work ended
	}
	if background {
		if st.BackgroundSince.IsZero() {
			st.BackgroundSince = st.IdleSince
			r.emit(t, "background-waiting", "idle while background work is still running; waiting for it to finish", "")
		}
		if !st.BackgroundWarned && now.Sub(st.BackgroundSince) >= backgroundWaitLimit {
			st.BackgroundWarned = true
			r.emitStall(t, "background work has not woken the runner for 4 hours; check it in the runner's tab")
		}
		return nil
	}
	st.BackgroundSince, st.BackgroundWarned = time.Time{}, false
	if t.Unreported >= 2 {
		return nil
	}
	minutes := int(idle.Minutes())
	what := "without a report"
	if t.Unreported == 0 {
		text := r.idleNudgeText(adapter.Harness(), minutes)
		if err := r.typePrompt(ctx, t, t.Herdr.PaneID, text); err != nil {
			// The ladder stays where it is and tries again after another
			// stretch, so a later stalled line never claims a nudge.
			st.IdleSince = now
			r.emit(t, "nudge-failed", fmt.Sprintf("idle at its prompt for %d min %s; the nudge could not be typed: %v", minutes, what, err), "")
			return nil
		}
	}
	before := t.Unreported
	attempt := task.AttemptOf(t)
	cur, err := r.Store.Update(t.ID, func(t *task.Task) error {
		if t.Status != task.Running || task.AttemptOf(t) != attempt || t.Unreported != before || t.PendingDone != nil {
			return errNotRunning // a report, a send or a turn end came first
		}
		t.Unreported++
		return nil
	})
	switch {
	case before == 0:
		// Typed either way: the runner got the nudge.
		r.emit(t, "nudged", fmt.Sprintf("idle at its prompt for %d min %s; nudged", minutes, what), "")
	case err == nil:
		r.emit(cur, "stalled", fmt.Sprintf("idle at its prompt for %d min %s, after a nudge; the runner is left open", minutes, what), "")
	}
	return nil
}

// limitedInstead handles a runner whose screen shows its agent's usage-limit
// line, which a nudge cannot help. It reports whether the caller should skip
// its nudge. With a fallback agent left it returns the task for the caller to
// switch once it holds no progress lock; otherwise it emits usage-limit news
// once.
func (r *Runner) limitedInstead(ctx context.Context, t *task.Task, st *progressState) (bool, *task.Task) {
	if !r.usageLimited(ctx, t) {
		st.LimitNoted = false
		return false, nil
	}
	if r.switchable(t) {
		return true, t
	}
	if !st.LimitNoted {
		st.LimitNoted = true
		r.emit(t, "usage-limit", limitNews, "")
	}
	return true, nil
}

// idleInBackground reports whether t's agent waits on background work of
// its own, which wakes it: as its last turn-end hook listed it, or, when
// the hook listed none, as its screen shows it.
func (r *Runner) idleInBackground(ctx context.Context, t *task.Task, adapter harness.Adapter) (bool, error) {
	if t.Background != nil {
		return *t.Background, nil
	}
	return adapter.WorksInBackground(func(lines int) (string, error) { return r.Herdr.PaneRead(ctx, t.Herdr.PaneID, lines) })
}

func (r *Runner) progressPath(id string) string {
	return filepath.Join(r.Store.TaskDir(id), "progress.json")
}

// loadProgress reads the task's progress state; a missing or unreadable file
// starts afresh.
func (r *Runner) loadProgress(id string) progressState {
	var st progressState
	data, err := os.ReadFile(r.progressPath(id))
	if err == nil && json.Unmarshal(data, &st) == nil {
		return st
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "hrk: %s: read progress: %v\n", id, err)
	}
	return progressState{}
}

func (r *Runner) saveProgress(id string, st progressState) {
	data, err := json.Marshal(st)
	if err == nil {
		err = fsutil.WriteFileAtomic(r.progressPath(id), data, 0o600)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "hrk: %s: save progress: %v\n", id, err)
	}
}

// emitStall records a sampled stall only while the observed attempt runs.
func (r *Runner) emitStall(observed *task.Task, summary string) {
	unlock, err := r.Store.LockFile(observed.ID, "task.lock")
	if err != nil {
		return
	}
	defer unlock()
	cur, err := r.Store.Get(observed.ID)
	if err == nil && cur.Status == task.Running && task.AttemptOf(cur) == task.AttemptOf(observed) {
		r.emit(cur, "stalled", summary, "")
	}
}
