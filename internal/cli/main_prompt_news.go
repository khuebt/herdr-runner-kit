package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/wait"
)

// promptNewsHolder names the hook in the cursor lock.
const promptNewsHolder = "prompt"

// Time given to the auto re-arm hook to let go of the cursor lock once it is
// asked to, and how often the lock is tried meanwhile. The prompt hook runs
// before the user's message reaches the model, so it must stay brief.
var (
	promptNewsLockWait = 3 * time.Second
	promptNewsLockPoll = 50 * time.Millisecond
)

// newPromptNewsCommand is the main session's UserPromptSubmit hook. Claude
// adds what it prints to the user's message, so quiet news that would
// otherwise wait for the next wake arrives at no extra wake. Errors are
// swallowed on purpose: the hook must never hold back or block the message.
func newPromptNewsCommand() *cobra.Command {
	return &cobra.Command{
		Use:    "__promptnews",
		Hidden: true,
		Args:   cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			runPromptNewsHook(cmd)
		},
	}
}

// runPromptNewsHook serves only the main session it really runs in, like the
// Stop hook. It returns what it did: "delivered", or the reason it left the
// news alone.
func runPromptNewsHook(cmd *cobra.Command) (reason string) {
	// A panic would exit with status 2, which blocks the user's message.
	defer func() {
		if recover() != nil {
			reason = "error"
		}
	}()
	dir, err := stateDir()
	if err != nil {
		return "error"
	}
	payload, err := readHookPayload(cmd)
	if err != nil {
		return "error"
	}
	r, owner, _, reason := trustedMain(cmd.Context(), dir, &payload)
	if reason != "" {
		return reason
	}
	opts := wait.Options{Owner: owner, Holder: promptNewsHolder}
	// A wake the main took in but did not fetch showed it its news already,
	// so that news does not hold back the quiet lines after it.
	if mark, standing, err := wait.Offered(r.Store, opts); err == nil && standing && offerReceived(mark, payload.TranscriptPath) {
		opts.Shown = mark.Offset
	}
	publish := func(lines []string) error {
		note := "They need no action and no wait."
		if slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, wait.NeedsActionMark) }) {
			// News that wakes the main, which an earlier wake may not have
			// shown it, goes past the cursor with the quiet lines.
			note = "Lines that start with `" + wait.NeedsActionMark + "` are news that wakes you, which an earlier wake may not have shown you: act on them as you would on a wake, without hrk wait. The other lines need no action and no wait."
		}
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "herdr-runner-kit quiet news\n%s\nRelay these lines to the user as is, with your answer. %s\n", strings.Join(lines, "\n"), note)
		return err
	}
	var deadline time.Time
	for {
		lines, err := takeQuietNews(r, opts, publish)
		if err == nil {
			if len(lines) == 0 {
				return "no-news"
			}
			return "delivered"
		}
		var held *state.HeldError
		if !errors.As(err, &held) {
			return "error"
		}
		if deadline.IsZero() {
			// Quiet news waits and the hook that keeps it holds the cursor.
			if held.Holder != autoarmHolder || !stopAutoarm(cmd.Context(), held.PID) {
				return "locked"
			}
			deadline = time.Now().Add(promptNewsLockWait)
		} else if time.Now().After(deadline) {
			return "locked"
		}
		time.Sleep(promptNewsLockPoll)
	}
}

// takeQuietNews is replaced by tests.
var takeQuietNews = wait.TakeQuiet

// stopAutoarm and handOverAutoarm are replaced by tests, which cannot
// signal their own process.
var (
	stopAutoarm     = signalAutoarm
	handOverAutoarm = func(ctx context.Context, pid int) bool { return signalHook(ctx, pid, syscall.SIGUSR2) }
)

// signalAutoarm asks the Stop hook that holds the cursor to yield it. That
// hook keeps the quiet news in memory and offers it again later, so only it
// can let go of the cursor before it moves: the news must not reach the model
// twice. It gives the cursor up, pauses, and goes on waiting from the cursor
// this hook leaves, so a waiter survives even when the turn the message
// starts ends without a Stop hook, as an interrupted or failed turn does. The
// process is checked to be the hook before it is signalled, since a lock file
// can name a process that has long exited.
func signalAutoarm(ctx context.Context, pid int) bool {
	return signalHook(ctx, pid, syscall.SIGUSR1)
}

// signalHook sends sig to pid if that process is a Stop hook.
func signalHook(ctx context.Context, pid int, sig syscall.Signal) bool {
	if pid <= 1 || pid == os.Getpid() {
		return false
	}
	out, err := exec.CommandContext(ctx, "ps", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), " __autoarm") {
		return false
	}
	return syscall.Kill(pid, sig) == nil
}
