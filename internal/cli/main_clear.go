package cli

import (
	"cmp"
	"os"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/harness"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// newMainClearCommand is the main session's SessionStart hook for /clear.
// /clear starts a conversation with a new session id in the same Claude
// process, whose environment still names the old one in HRK_MAIN_SESSION_ID,
// so every launch check would refuse it and its news would go nowhere. The
// hook records the new id as the same main. Errors are swallowed on purpose:
// the hook must never get in the way of the new conversation.
func newMainClearCommand() *cobra.Command {
	return &cobra.Command{
		Use:    "__mainclear",
		Hidden: true,
		Args:   cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			runMainClearHook(cmd)
		},
	}
}

// runMainClearHook links the session a /clear started to the main it cleared,
// with that main's owner, so the owner's attached projects and news follow it.
// Only the Claude process hrk main launched may do so: the hook runs in every
// Claude session, and a runner or an unrelated session that got linked would
// become that main. It returns "rebound", or why it left the session alone.
func runMainClearHook(cmd *cobra.Command) (reason string) {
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
	if payload.Source != "clear" {
		return "not-clear"
	}
	original := os.Getenv(runner.MainSessionIDEnv)
	store := state.OpenForRead(dir)
	if original == "" || original == payload.SessionID || runner.InsideRunner(os.Getenv, payload.SessionID, store) ||
		harness.MainUsesExtension(task.Harness(os.Getenv(mainNewsHarnessEnv))) {
		return "not-main"
	}
	// The launch process must be the Claude process that runs this hook, not
	// merely an ancestor: a Claude started from the main's shell inherits its
	// environment too.
	pid := runner.MainProcessPID(os.Getenv, original, nil)
	if pid == 0 || (pid != os.Getppid() && pid != hookClaude()) {
		return "not-main"
	}
	r, err := openRunner()
	if err != nil {
		return "error"
	}
	owner := cmp.Or(r.Store.MainSessionOwner(original), os.Getenv(runner.MainOwnerEnv))
	if owner == "" {
		return "no-owner"
	}
	if err := r.Store.RecordParkedMain(payload.SessionID, payload.TranscriptPath, owner, original); err != nil {
		return "error"
	}
	return "rebound"
}
