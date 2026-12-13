package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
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
	dir, err := stateDir()
	if err != nil {
		return "error"
	}
	var event state.Event
	defer func() {
		if reason == "delivered" {
			// Only a delivery is worth an event: this hook runs on every
			// message of every Claude session.
			_ = state.OpenForRead(dir).Append(event)
		}
	}()
	payload, err := readHookPayload(cmd)
	if err != nil {
		return "error"
	}
	r, owner, _, reason := trustedMain(cmd.Context(), dir, &payload)
	if reason != "" {
		return reason
	}
	opts := wait.Options{Owner: owner, Holder: promptNewsHolder}
	publish := func(lines []string) error {
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "herdr-runner-kit quiet news\n%s\nRelay these lines to the user as is, with your answer. They need no action and no wait.\n", strings.Join(lines, "\n"))
		return err
	}
	var deadline time.Time
	for {
		lines, err := wait.TakeQuiet(r, opts, publish)
		if err == nil {
			if len(lines) == 0 {
				return "no-news"
			}
			event = state.Event{Type: "prompt-news", Owner: owner, SessionID: payload.SessionID, Summary: strconv.Itoa(len(lines)) + " quiet lines"}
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

// stopAutoarm is replaced by tests, which cannot signal their own process.
var stopAutoarm = signalAutoarm

// signalAutoarm asks the Stop hook that holds the cursor to let go of it. That
// hook keeps the quiet news in memory and offers it again later, so only it
// can be stopped before the cursor moves: the news must not reach the model
// twice. It re-arms at the end of the turn this message starts. The process
// is checked to be the hook before it is signalled, since a lock file can
// name a process that has long exited.
func signalAutoarm(ctx context.Context, pid int) bool {
	if pid <= 1 || pid == os.Getpid() {
		return false
	}
	out, err := exec.CommandContext(ctx, "ps", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), " __autoarm") {
		return false
	}
	return syscall.Kill(pid, syscall.SIGTERM) == nil
}
