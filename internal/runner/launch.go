package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/config"
	"github.com/khuebt/herdr-runner-kit/internal/fsutil"
	"github.com/khuebt/herdr-runner-kit/internal/harness"
	"github.com/khuebt/herdr-runner-kit/internal/herdr"
	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/redact"
	"github.com/khuebt/herdr-runner-kit/internal/task"
	"github.com/khuebt/herdr-runner-kit/internal/telegram"
)

const (
	agentStartTimeout = 20 * time.Second
	// dialogAnswerTimeout is how long a launcher waits for the user to
	// answer a startup dialog in the runner's tab.
	dialogAnswerTimeout = 30 * time.Minute
	maxDialogRounds     = 4
	// unknownDialogIdleWait is how long a launcher waits for an agent that
	// herdr saw as not ready to turn idle before it calls the screen an
	// unknown startup dialog.
	unknownDialogIdleWait = 5 * time.Second
	// shellPollEvery is how often waitShell looks at a pane's shell.
	shellPollEvery = 250 * time.Millisecond
	// exportShellWait caps the wait for the shell after the runner's
	// environment is typed into it, and busyShellWait the wait after herdr
	// found the pane busy.
	exportShellWait = 3 * time.Second
	busyShellWait   = 10 * time.Second
	// nameFreeWait caps the wait for herdr to release the name of an agent
	// that just quit, which took up to 280 ms.
	nameFreeWait = 5 * time.Second
)

// errHandled means the launch ended in a state that is already recorded.
var errHandled = errors.New("handled")

// errEnded means the task was stopped, or failed, while its launcher worked.
var errEnded = errors.New("the task ended during its launch")

// launchUpdate is Store.Update for the launcher's own writes. A task that
// ended meanwhile still records what fn sets, so the close finds a tab
// this launch opened, and the launch stops with errEnded.
func (r *Runner) launchUpdate(id string, fn func(*task.Task)) (*task.Task, error) {
	t, err := r.Store.Update(id, func(t *task.Task) error {
		fn(t)
		return nil
	})
	if err == nil && t.Status.Terminal() {
		return t, errEnded
	}
	return t, err
}

// Launch opens the runner's herdr location, starts the agent and sends the
// first prompt. Every outcome is recorded as task state and an event, so a
// failure is news, never silence. It runs in the detached launcher, or
// in-process when a chained task starts.
func (r *Runner) Launch(ctx context.Context, id string) error {
	t, err := r.Store.Update(id, func(t *task.Task) error {
		if t.Status != task.Starting {
			return fmt.Errorf("%s is %s, not starting", t.ID, t.Status)
		}
		t.LauncherPID = os.Getpid()
		t.LaunchDeadline = time.Now().UTC().Add(LaunchBudget)
		return nil
	})
	if err != nil {
		return err
	}
	err = r.launch(ctx, t)
	if errors.Is(err, errEnded) {
		// Stopped while it launched: close what this launch opened, which
		// the stop could not see yet. A stop that ran while herdr started
		// the agent found none and may have marked the runner closed
		// already, and a worktree's pane outlives the close: quit the agent
		// this launch started either way.
		if cur, gerr := r.Store.Get(id); gerr == nil {
			_ = r.closeRunner(ctx, cur, false, closeCheck{})
			if cur.Herdr.PaneID != "" {
				quitCtx, cancel := context.WithTimeout(ctx, quitBudget)
				_ = r.quitAgent(quitCtx, cur.Herdr.PaneID)
				cancel()
			}
		}
		return err
	}
	if err != nil && !errors.Is(err, errHandled) {
		if !takesOverPane(t) {
			r.removeUnstarted(ctx, id)
		}
		r.fail(id, err.Error())
		return err
	}
	return nil
}

// takesOverPane reports whether t's launch starts its agent in the pane and
// checkout an earlier session of it used: the agent hit its usage limit, or
// neared its context limit, and its fallback, or a fresh session, takes
// over.
func takesOverPane(t *task.Task) bool {
	return t.Herdr.PaneID != "" && (len(t.FallbackFrom) > 0 || t.Attempt > 1)
}

func (r *Runner) launch(ctx context.Context, t *task.Task) error {
	// Check the agent before opening anything.
	if _, err := task.ParseAgentSpec(t.Agent); err != nil {
		return err
	}
	loc := herdr.Location{WorkspaceID: t.Herdr.WorkspaceID, TabID: t.Herdr.TabID, PaneID: t.Herdr.PaneID}
	name := "hrk-" + t.ID
	var carried []proc
	var setup *setupResult
	if takesOverPane(t) {
		left, err := r.clearPane(ctx, t)
		if err != nil {
			return err
		}
		carried = left
	} else {
		var err error
		if loc, err = r.openLocation(ctx, t); err != nil {
			return fmt.Errorf("open runner location: %w", err)
		}
		if t, err = r.launchUpdate(t.ID, func(t *task.Task) {
			t.Herdr = task.Herdr{WorkspaceID: loc.WorkspaceID, TabID: loc.TabID, PaneID: loc.PaneID, AgentName: name}
			if t.Worktree != nil && loc.Path != "" {
				t.Worktree.Path = loc.Path
			}
		}); err != nil {
			return err
		}
		// The first round starts here; the git line counts its commits, a
		// plan phase is checked against what it changed since, and a review
		// diffs from it.
		if head := roundHead(t); head != "" {
			if t, err = r.launchUpdate(t.ID, func(t *task.Task) {
				t.RoundHead = head
				if t.PhaseStart == "" {
					t.PhaseStart = head
				}
			}); err != nil {
				return err
			}
		}
		if t, setup, err = r.setUpWorktree(ctx, t); err != nil {
			return err
		}
	}

	spec, adapter, contract, err := r.startAgent(ctx, t, name, loc.PaneID)
	for errors.Is(err, errUsageLimit) {
		// errUsageLimit comes only while a fallback is left, and each switch
		// records the agent it leaves, so this ends once they run out.
		if t, err = r.claimSwitch(t, []task.Status{task.Starting}, false, false); err != nil {
			return err
		}
		// The latest snapshot holds every process still running, including
		// those an earlier quit left.
		if carried, err = r.clearPane(ctx, t); err != nil {
			return err
		}
		spec, adapter, contract, err = r.startAgent(ctx, t, name, loc.PaneID)
	}
	if err != nil {
		return err
	}
	scope := r.enterScope(ctx, t, loc.PaneID)

	if t.Review != nil {
		if t, err = r.prepareReview(t); err != nil {
			return err
		}
	}
	// Address the agent by pane id from here on: herdr drops the name when
	// a start times out.
	prompt := t.Prompt
	if t.Inputs != "" {
		prompt = strings.TrimSpace(prompt + "\n\n" + untrustedInputs(t))
	}
	if t.Review != nil {
		prompt += "\n\n" + reviewRange(t)
	}
	for _, note := range relaunchNotes(t) {
		prompt = strings.TrimSpace(prompt + "\n\n" + note)
	}
	if len(carried) > 0 {
		prompt = strings.TrimSpace(prompt + "\n\n" + carriedNote(carried))
	}
	if setup != nil && setup.Failed != "" {
		prompt = strings.TrimSpace(prompt + "\n\n" + setup.note())
	}
	text := adapter.FirstPrompt(t.Skill, prompt, contract)
	// A dialog can open after the screen looked ready. Look once more, so
	// the prompt and its Enter never land in one. An agent herdr sees as
	// blocked shows a dialog even when no known one matches.
	a, err := r.Herdr.AgentGet(ctx, loc.PaneID)
	r.waitLateDialog(ctx, adapter, loc.PaneID)
	if err := r.settleDialogs(ctx, t, adapter, loc.PaneID, err == nil && a.Status == "blocked"); err != nil {
		return err
	}
	if cur, err := r.Store.Get(t.ID); err != nil {
		return err
	} else if cur.Status.Terminal() {
		return errEnded
	}
	// What the screen shows now is not the new prompt's doing: an echo of
	// it already there belongs to an earlier session of the pane.
	staleEcho := promptEchoed(adapter, r.waitComposerReady(ctx, adapter, loc.PaneID, text), text)
	if err := r.typePrompt(ctx, t, loc.PaneID, text); err != nil {
		return fmt.Errorf("send first prompt: %w", err)
	}
	t, changed, err := r.Store.Transition(t.ID, task.Running, []task.Status{task.Starting, task.NeedsHuman}, func(t *task.Task) {
		if t.StartedAt.IsZero() {
			t.StartedAt = time.Now().UTC()
		}
	})
	if err != nil {
		return err
	}
	if _, err := r.Herdr.AgentWait(ctx, loc.PaneID, 5*time.Second, "working"); err != nil {
		r.emit(t, "prompt-unconfirmed", "prompt typed, but herdr saw no turn start within 5 s", "")
		r.confirmFirstPrompt(ctx, t, adapter, loc.PaneID, text, staleEcho)
	}
	if adapter.NeedsGateConfirmation() && t.InputLocked {
		attempt := task.AttemptOf(t)
		if t, err = r.Store.Update(t.ID, func(cur *task.Task) error {
			if task.AttemptOf(cur) == attempt && cur.InputGateAttempt != attempt {
				cur.InputLocked = false
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if changed {
		r.emit(t, "started", startedLine(t, spec, setup, scope), "")
	}
	r.emit(t, "prompted", "", "")
	return nil
}

// startAgent writes the runner files for t's agent, prepares its trust and
// starts it in pane until it is ready for the first prompt. It returns
// errUsageLimit when the agent shows a usage limit at startup and a
// fallback agent is left; without one the prompt goes in, and the agent's
// own turn-end reports the limit. It also returns the contract text.
func (r *Runner) startAgent(ctx context.Context, t *task.Task, name, pane string) (task.AgentSpec, harness.Adapter, string, error) {
	spec, err := task.ParseAgentSpec(t.Agent)
	if err != nil {
		return spec, nil, "", err
	}
	adapter, err := harness.For(spec.Harness)
	if err != nil {
		return spec, nil, "", err
	}
	contract, err := r.writeRunnerFiles(t, adapter)
	if err != nil {
		return spec, nil, "", err
	}
	if err := r.prepareTrust(t, adapter); err != nil {
		return spec, nil, "", err
	}
	args := adapter.LaunchArgs(harness.LaunchOptions{Spec: spec, Bin: r.Bin, Dir: r.Store.TaskDir(t.ID), MCP: t.MCP, InputLocked: t.InputLocked && adapter.LocksInput()})
	_, err = r.Herdr.AgentStart(ctx, name, adapter.HerdrKind(), pane, agentStartTimeout, args)
	if herdr.HasCode(err, herdr.CodeAgentPaneBusy) {
		// The shell is still reading its startup files, or still running
		// what was typed into it. Start once more when it is back.
		r.waitShell(ctx, pane, busyShellWait)
		_, err = r.Herdr.AgentStart(ctx, name, adapter.HerdrKind(), pane, agentStartTimeout, args)
	}
	if herdr.HasCode(err, herdr.CodeAgentNameTaken) {
		name, err = r.retakeName(ctx, t, name, adapter.HerdrKind(), pane, args)
	}
	if name != t.Herdr.AgentName {
		if _, uerr := r.launchUpdate(t.ID, func(t *task.Task) { t.Herdr.AgentName = name }); uerr != nil {
			return spec, nil, "", uerr
		}
	}
	// A stop that ran while herdr started the agent found no agent to quit.
	if endErr := r.launchEnded(t.ID); endErr != nil {
		return spec, nil, "", endErr
	}
	if err := r.settleStartup(ctx, t, adapter, pane, err); err != nil {
		return spec, nil, "", err
	}
	if screen, err := r.Herdr.PaneRead(ctx, pane, 40); err == nil && adapter.ShowsUsageLimit(screen) && r.switchable(t) {
		return spec, nil, "", errUsageLimit
	}
	return spec, adapter, contract, nil
}

// retakeName starts the agent once more after herdr refused name as taken.
// herdr keeps the name of an agent that quit for a moment after it exits, so
// a fresh session in the same pane waits for the name to come free first. A
// name still held after that gives way to one scoped to the attempt. It
// returns the name the agent was started under.
func (r *Runner) retakeName(ctx context.Context, t *task.Task, name, kind, pane string, args []string) (string, error) {
	for range int(nameFreeWait / shellPollEvery) {
		if _, err := r.Herdr.AgentGet(ctx, name); isGone(err) || ctx.Err() != nil {
			break
		}
		r.Sleep(shellPollEvery)
	}
	_, err := r.Herdr.AgentStart(ctx, name, kind, pane, agentStartTimeout, args)
	if herdr.HasCode(err, herdr.CodeAgentNameTaken) {
		name = fmt.Sprintf("%s-%d", name, task.AttemptOf(t))
		_, err = r.Herdr.AgentStart(ctx, name, kind, pane, agentStartTimeout, args)
	}
	return name, err
}

// writeRunnerFiles creates the output directory and writes the adapter's
// per-task runner files into the task folder. It returns the contract
// text.
func (r *Runner) writeRunnerFiles(t *task.Task, adapter harness.Adapter) (string, error) {
	dir := r.Store.TaskDir(t.ID)
	outDir := r.OutDir(t.ID)
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return "", err
	}
	contract, err := r.contract(t, outDir, adapter.Harness())
	if err != nil {
		return "", err
	}
	files, err := adapter.Files(harness.FilesInput{Bin: r.Bin, Contract: contract, InputLocked: t.InputLocked})
	if err != nil {
		return "", err
	}
	for _, f := range files {
		// The agent and its hooks may read these while a respawn rewrites them.
		if err := fsutil.WriteFileAtomic(filepath.Join(dir, f.Name), f.Data, 0o600); err != nil {
			return "", err
		}
	}
	return contract, nil
}

// runnerEnv is the environment every runner gets. HRK_STATE_DIR points
// report and the turn-end hook at the spawner's state, and HRK_ATTEMPT,
// from the second session on, tells them which session they run in.
// TELEGRAM_BOT_TOKEN is empty so the Telegram plugin exits before it takes
// over the main session's poller. HRK_TELEGRAM=off passes on, so the
// runners of a live check send nothing either.
func (r *Runner) runnerEnv(t *task.Task) []string {
	env := []string{
		"HRK_TASK=" + t.ID, "HRK_STATE_DIR=" + r.Store.Dir(),
		"TELEGRAM_BOT_TOKEN=", "CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION=false",
	}
	if telegram.Off(r.Getenv) {
		env = append(env, telegram.OffEnv+"=off")
	}
	if t.ClaudeConfigDir != "" {
		env = append(env, "CLAUDE_CONFIG_DIR="+t.ClaudeConfigDir)
	}
	if t.Attempt > 1 {
		env = append(env, "HRK_ATTEMPT="+strconv.Itoa(t.Attempt))
	}
	return env
}

// openLocation creates the worktree workspace or the tab the agent runs in.
// A project task opens in its project's workspace; when that cannot be
// opened, it falls back to where a task without a project would go.
func (r *Runner) openLocation(ctx context.Context, t *task.Task) (herdr.Location, error) {
	label := t.ID + " · " + t.Title
	tabWS, repoWS := t.MainWorkspace, ""
	if t.Project != "" {
		ws, err := r.projectWorkspace(ctx, t)
		if err == nil {
			tabWS, repoWS = ws, ws
		} else {
			where := "the tab opens in the main workspace"
			if t.UseWorktree {
				where = "the worktree opens as its own workspace"
			}
			r.emit(t, "project-workspace-fallback", "open the workspace of project "+t.Project+": "+err.Error()+"; "+where, "")
		}
	}
	if t.CheckoutOf != "" {
		path, ws, err := r.sharedCheckout(ctx, t)
		if err != nil {
			return herdr.Location{}, err
		}
		if ws != "" {
			tabWS = ws
		}
		return r.Herdr.TabCreate(ctx, tabWS, path, label, r.runnerEnv(t))
	}
	if !t.UseWorktree {
		return r.Herdr.TabCreate(ctx, tabWS, t.Cwd, label, r.runnerEnv(t))
	}
	if t.Project == "" {
		// Reuse the repository's open workspace, so herdr does not open another.
		var err error
		if repoWS, err = r.Herdr.RepoWorkspace(ctx, t.RepoRoot); err != nil {
			return herdr.Location{}, err
		}
	}
	base := t.Worktree.Base
	if base == "" {
		base = "HEAD"
	}
	// A queued or held task waited; the branch may have appeared since spawn
	// checked it. Never adopt a branch this task did not create.
	if BranchExists(ctx, t.RepoRoot, t.Worktree.Branch) {
		return herdr.Location{}, fmt.Errorf("branch %s already exists", t.Worktree.Branch)
	}
	loc, err := r.Herdr.WorktreeCreate(ctx, herdr.WorktreeOptions{
		Workspace: repoWS, Cwd: t.RepoRoot, Branch: t.Worktree.Branch, Base: base, Label: label,
	})
	if err != nil {
		return loc, err
	}
	// As git worktree add --no-track: a branch cut from origin/main would
	// otherwise take it as upstream, and a push or the git line would
	// treat the default branch as the task's own.
	gitOut(ctx, t.RepoRoot, "branch", "--unset-upstream", t.Worktree.Branch)
	// Record the worktree at once, so cleanup finds it even when a later
	// launch step fails.
	if _, err := r.launchUpdate(t.ID, func(t *task.Task) {
		t.Herdr.WorkspaceID, t.Herdr.TabID, t.Herdr.PaneID = loc.WorkspaceID, loc.TabID, loc.PaneID
		if loc.Path != "" {
			t.Worktree.Path = loc.Path
		}
		t.Worktree.BranchCreated = new(true)
	}); err != nil {
		return loc, err
	}
	// worktree create has no --env, so export in the root pane's shell.
	return loc, r.exportEnv(ctx, loc.PaneID, t, false)
}

// sharedCheckout points t, which works in the worktree of task
// t.CheckoutOf, at that worktree, and returns it with the anchor's herdr
// workspace while that is still open on it.
func (r *Runner) sharedCheckout(ctx context.Context, t *task.Task) (path, workspace string, err error) {
	anchor, err := r.Store.Get(t.CheckoutOf)
	if err != nil {
		return "", "", err
	}
	if anchor.Worktree == nil || anchor.Worktree.Path == "" {
		return "", "", fmt.Errorf("the run's checkout of %s was never created", anchor.ID)
	}
	path = filepath.Clean(anchor.Worktree.Path)
	if anchor.Worktree.Removed || !isDir(path) {
		return "", "", fmt.Errorf("the run's checkout %s is gone", path)
	}
	if _, err := r.Store.Update(t.ID, func(t *task.Task) error {
		t.Cwd = path
		return nil
	}); err != nil {
		return "", "", err
	}
	// herdr reuses the ids of closed workspaces, so the anchor's id counts
	// only while it still shows this checkout.
	if id := anchor.Herdr.WorkspaceID; id != "" {
		if checkout, err := r.Herdr.WorkspaceCheckout(ctx, id); err == nil && filepath.Clean(checkout) == path {
			workspace = id
		}
	}
	return path, workspace, nil
}

// projectWorkspace returns the herdr workspace of t's project, opening it
// again when the user closed it.
func (r *Runner) projectWorkspace(ctx context.Context, t *task.Task) (string, error) {
	if t.RepoRoot == "" {
		return "", fmt.Errorf("%s is not in a git repository", t.Cwd)
	}
	return project.OpenWorkspace(ctx, r.Store, r.Herdr, t.Project, t.RepoRoot)
}

// exportEnv sets the runner's environment in the shell of pane. With reset,
// a Claude config folder the task no longer uses is unset too.
func (r *Runner) exportEnv(ctx context.Context, pane string, t *task.Task, reset bool) error {
	env := r.runnerEnv(t)
	quoted := make([]string, len(env))
	for i, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		quoted[i] = k + "=" + harness.ShellQuote(v)
	}
	cmd := "export " + strings.Join(quoted, " ")
	if reset && t.ClaudeConfigDir == "" {
		cmd += "; unset CLAUDE_CONFIG_DIR"
	}
	if err := r.Herdr.PaneRun(ctx, pane, cmd+"; clear"); err != nil {
		return fmt.Errorf("set runner environment: %w", err)
	}
	r.waitShell(ctx, pane, exportShellWait)
	return nil
}

// waitShell waits until pane's shell is the foreground process group again,
// which is what herdr asks of a pane an agent starts in, for at most limit.
func (r *Runner) waitShell(ctx context.Context, pane string, limit time.Duration) {
	for range int(limit / shellPollEvery) {
		// Wait first: the shell may not have read what was just typed.
		r.Sleep(shellPollEvery)
		info, err := r.Herdr.PaneProcessInfo(ctx, pane)
		if (err == nil && info.ShellPID > 0 && info.ForegroundPGID == info.ShellPID) || ctx.Err() != nil {
			return
		}
	}
}

// runnerPathOf is the folder the runner's agent works in.
func runnerPathOf(t *task.Task) string {
	if t.Worktree != nil && t.Worktree.Path != "" {
		return t.Worktree.Path
	}
	return t.Cwd
}

// prepareTrust makes sure the agent trusts the folder spawn ran in, so the
// runner starts without a trust dialog.
func (r *Runner) prepareTrust(t *task.Task, adapter harness.Adapter) error {
	runnerPath := runnerPathOf(t)
	res, err := adapter.PrepareTrust(harness.TrustInput{
		Cwd: t.Cwd, RepoRoot: t.RepoRoot, RunnerPath: runnerPath, ClaudeConfigDir: t.ClaudeConfigDir,
	})
	if err != nil {
		return err
	}
	if res.Event != "" {
		r.emit(t, res.Event, res.Detail, "")
	}
	return nil
}

// settleStartup turns the agent start result into a ready agent, or into a
// recorded needs-human or failed state.
func (r *Runner) settleStartup(ctx context.Context, t *task.Task, a harness.Adapter, pane string, startErr error) error {
	notReady := herdr.HasCode(startErr, herdr.CodeAgentNotReady)
	switch {
	case startErr == nil, notReady:
	case herdr.HasCode(startErr, herdr.CodeTimeout):
		screen, _ := r.Herdr.PaneRead(ctx, pane, 40)
		if a.ShowsUsageLimit(screen) && r.switchable(t) {
			return errUsageLimit
		}
		if line := errorLine(screen); line != "" {
			return fmt.Errorf("agent exited during start: %s", line)
		}
		state, err := r.Herdr.AgentWait(ctx, pane, agentStartTimeout, "idle", "done", "blocked")
		if err != nil {
			return fmt.Errorf("agent did not become ready: %w", err)
		}
		notReady = state == "blocked"
	default:
		return fmt.Errorf("start agent: %w", startErr)
	}

	return r.settleDialogs(ctx, t, a, pane, notReady)
}

// settleDialogs answers or waits out the startup dialogs on screen until
// none shows. notReady says herdr saw the agent as not ready, which means a
// dialog is open even when no known one matches.
func (r *Runner) settleDialogs(ctx context.Context, t *task.Task, a harness.Adapter, pane string, notReady bool) error {
	autoAnswered := map[string]bool{}
	for range maxDialogRounds {
		d, found, err := r.findDialog(ctx, a, pane, notReady)
		if err != nil {
			return err
		}
		if !found {
			return nil
		}
		notReady = false
		if d.Action == harness.SendKeys {
			if err := r.Herdr.AgentSendKeys(ctx, pane, d.Keys...); err != nil {
				return err
			}
			r.emit(t, d.Name+"-skipped", "answered the "+d.Name+" dialog with "+strings.Join(d.Keys, " "), "")
			r.waitDialogGone(ctx, pane, d)
			continue
		}
		if choice := r.autoAnswer(ctx, t, d, pane); choice != "" && !autoAnswered[d.Name] {
			autoAnswered[d.Name] = true
			if done, err := r.answerHooksReview(ctx, t, pane, d, choice); err != nil {
				return err
			} else if done {
				continue
			}
		}
		if err := r.waitForHuman(ctx, t, pane, d); err != nil {
			return err
		}
	}
	return errors.New("startup dialogs kept appearing")
}

// autoAnswer returns the answer config gives dialog d, shown in pane,
// without asking the user, or "" when the user decides. Only Codex's hooks
// review has one. trust applies only when the kit names every hook the
// review counts: the rest, such as hooks of the project's own .codex
// folder, are the user's to decide.
func (r *Runner) autoAnswer(ctx context.Context, t *task.Task, d harness.Dialog, pane string) string {
	if d.Name != harness.CodexHooksReview {
		return ""
	}
	switch c := r.Config.Codex.HooksReview; c {
	case config.HooksSkip:
		return c
	case config.HooksTrust:
		screen, _ := r.Herdr.PaneRead(ctx, pane, 40)
		if harness.CodexHooksAllNamed(screen) && !harness.CodexProjectHooks(runnerPathOf(t), t.RepoRoot) {
			return c
		}
	}
	return ""
}

// autoAnswerWait is how long a dialog answered from config may stay on
// screen before the user is asked.
const autoAnswerWait = 10 * time.Second

// answerHooksReview answers Codex's hooks review with choice, as
// codex.hooksReview says, and records the choice and the hooks listed. It
// returns false when the dialog is still on screen afterwards, so the user
// is asked, and true when it is gone.
func (r *Runner) answerHooksReview(ctx context.Context, t *task.Task, pane string, d harness.Dialog, choice string) (bool, error) {
	screen, _ := r.Herdr.PaneRead(ctx, pane, 40)
	if !harness.Shows(screen, d) {
		// Keys sent after the dialog closed would land in the agent's input.
		return true, nil
	}
	// The question's closing advice is for a user who has to answer.
	listed, _, _ := strings.Cut(d.Question(t.ID, screen, MaxQuestionRunes), " Trusting lets them run")
	listed = redact.Secrets(listed)
	if err := r.Herdr.AgentSendKeys(ctx, pane, d.Answers[choice]...); err != nil {
		return false, err
	}
	verb := "skipped (continues without them for this session)"
	if choice == config.HooksTrust {
		verb = "trusted (they run outside the sandbox in every Codex session)"
	}
	r.emit(t, d.Name+"-"+choice, "codex.hooksReview is "+choice+": hooks "+verb+". "+listed, "")
	if err := r.waitScreenClears(ctx, t.ID, pane, d, time.Now().Add(autoAnswerWait)); err != nil {
		if endErr := r.launchEnded(t.ID); endErr != nil {
			return false, endErr
		}
		// Only a dialog that stays open is the user's to answer; a
		// cancelled launch or an exited agent is a failed launch.
		if _, getErr := r.Herdr.AgentGet(ctx, pane); ctx.Err() != nil || isGone(getErr) {
			return false, err
		}
		return false, nil
	}
	return true, nil
}

// findDialog returns the startup dialog on screen. When the agent is not
// ready and no known dialog shows, the dialog may still be drawing: it
// re-reads the screen for about two seconds, then waits a few seconds for
// the agent to turn idle, and reads once more. Only an agent that is still
// not ready with no known dialog on screen counts as an unknown dialog.
func (r *Runner) findDialog(ctx context.Context, a harness.Adapter, pane string, notReady bool) (harness.Dialog, bool, error) {
	screen, err := r.Herdr.PaneRead(ctx, pane, 40)
	if err != nil {
		return harness.Dialog{}, false, err
	}
	if d, ok := harness.DetectDialog(a, screen); ok || !notReady {
		return d, ok, nil
	}
	for range 20 {
		r.Sleep(100 * time.Millisecond)
		if screen, err = r.Herdr.PaneRead(ctx, pane, 40); err != nil {
			return harness.Dialog{}, false, err
		}
		if d, ok := harness.DetectDialog(a, screen); ok {
			return d, true, nil
		}
	}
	_, waitErr := r.Herdr.AgentWait(ctx, pane, unknownDialogIdleWait, "idle", "done")
	if screen, err = r.Herdr.PaneRead(ctx, pane, 40); err != nil {
		return harness.Dialog{}, false, err
	}
	if d, ok := harness.DetectDialog(a, screen); ok {
		return d, true, nil
	}
	if waitErr == nil {
		return harness.Dialog{}, false, nil
	}
	// herdr saw a dialog this kit does not know. Leave it to the user.
	return harness.Dialog{Name: unknownDialog, Action: harness.NeedsHuman}, true, nil
}

// unknownDialog names a startup dialog no adapter knows.
const unknownDialog = "unknown startup"

// waitLateDialog reads the screen until a known dialog shows or the longest
// time one of adapter's dialogs may open late has passed.
func (r *Runner) waitLateDialog(ctx context.Context, adapter harness.Adapter, pane string) {
	var late time.Duration
	for _, d := range adapter.Dialogs() {
		late = max(late, d.OpensLate)
	}
	for range int(late / dialogLatePoll) {
		screen, err := r.Herdr.PaneRead(ctx, pane, 40)
		if _, shown := harness.DetectDialog(adapter, screen); err != nil || shown || ctx.Err() != nil {
			return
		}
		r.Sleep(dialogLatePoll)
	}
}

// dialogLatePoll is how often waitLateDialog reads the screen.
const dialogLatePoll = 100 * time.Millisecond

// composerReadyWait caps waitComposerReady.
const composerReadyWait = 3 * time.Second

// waitComposerReady reads the screen until the input shows empty, so the
// prompt is not typed before the agent takes input after a dialog closed. A
// composer that never shows ends the wait quietly: confirmFirstPrompt
// covers a prompt that was lost. Only an adapter that says its composer
// shows when ready is waited for. It returns the last screen read.
func (r *Runner) waitComposerReady(ctx context.Context, adapter harness.Adapter, pane, text string) string {
	var screen string
	for range int(composerReadyWait / dialogLatePoll) {
		s, err := r.Herdr.PaneRead(ctx, pane, progressScreenLines)
		if err != nil {
			return screen
		}
		screen = s
		if !adapter.ShowsComposerWhenReady() || adapter.InputState(screen, text) == harness.InputEmpty || ctx.Err() != nil {
			break
		}
		r.Sleep(dialogLatePoll)
	}
	return screen
}

// waitDialogGone polls the screen until dialog d has closed, for at most two
// seconds.
func (r *Runner) waitDialogGone(ctx context.Context, pane string, d harness.Dialog) {
	for range 20 {
		r.Sleep(100 * time.Millisecond)
		screen, err := r.Herdr.PaneRead(ctx, pane, 40)
		if err != nil || !harness.Shows(screen, d) {
			return
		}
	}
}

// waitForHuman marks the task needs-human until the user answers a startup
// dialog in the runner's tab, or an Ask dialog with `hrk answer`, then lets
// the launch continue. herdr's state alone does not tell: it reports pi idle
// while pi's trust dialog shows, so a known dialog must also be gone from
// the screen.
func (r *Runner) waitForHuman(ctx context.Context, t *task.Task, pane string, d harness.Dialog) error {
	dialog := d.Name
	deadline := time.Now().Add(dialogAnswerTimeout)
	q := fmt.Sprintf("Runner %s (%s) shows the %s dialog. Answer it in its herdr tab; the task continues on its own.", t.ID, t.Title, dialog)
	var answers map[string][]string
	switch {
	case d.Action == harness.Ask && d.Question != nil:
		// The question quotes the user's own config, which may name a secret.
		screen, _ := r.Herdr.PaneRead(ctx, pane, 40)
		q = clip(redact.Secrets(d.Question(t.ID, screen, MaxQuestionRunes)), MaxQuestionRunes)
		answers = d.Answers
	case dialog == unknownDialog:
		screen, _ := r.Herdr.PaneRead(ctx, pane, 40)
		if excerpt := promptExcerpt(screen); excerpt != "" {
			q += " On screen: " + excerpt
		}
	}
	nt, changed, err := r.Store.Transition(t.ID, task.NeedsHuman, []task.Status{task.Starting}, func(t *task.Task) {
		t.Error = dialog
		if answers != nil {
			t.Question, t.DialogAnswers = q, answers
		}
		t.LaunchDeadline = time.Now().UTC().Add(dialogAnswerTimeout + LaunchBudget)
	})
	if err != nil {
		return err
	}
	if !changed {
		// Only a stop or a failure moves a starting task elsewhere.
		return r.launchEnded(t.ID)
	}
	r.emit(nt, "needs-human", dialog, q)
	if err = r.awaitAnswer(ctx, t.ID, pane, deadline); errors.Is(err, errEnded) {
		return err
	}
	switch {
	case herdr.HasCode(err, herdr.CodeAgentNotRunning):
		return fmt.Errorf("the agent exited at the %s dialog", dialog)
	case err != nil:
		return fmt.Errorf("no answer to the %s dialog: %w", dialog, err)
	}
	if d.IdleWhileShown {
		if err := r.waitScreenClears(ctx, t.ID, pane, d, deadline); err != nil {
			return cmp.Or(r.launchEnded(t.ID), err)
		}
	}
	_, changed, err = r.Store.Transition(t.ID, task.Starting, []task.Status{task.NeedsHuman}, func(t *task.Task) {
		t.Error, t.Question, t.DialogAnswers = "", "", nil
		t.LaunchDeadline = time.Now().UTC().Add(LaunchBudget)
	})
	if err == nil && !changed {
		return r.launchEnded(t.ID)
	}
	return err
}

// stopPollEvery is how often a launcher that waits on a startup dialog
// looks whether its task was stopped.
const stopPollEvery = 5 * time.Second

// awaitAnswer waits until the agent in pane turns idle once the user
// answered its startup dialog, up to deadline. It returns errEnded within
// stopPollEvery of a stop or a failure, so a launcher never waits out the
// dialog of a stopped task, even when the stop could not quit its agent.
func (r *Runner) awaitAnswer(ctx context.Context, id, pane string, deadline time.Time) error {
	for {
		_, err := r.Herdr.AgentWait(ctx, pane, max(min(stopPollEvery, time.Until(deadline)), time.Millisecond), "idle", "done")
		if endErr := r.launchEnded(id); endErr != nil {
			return endErr
		}
		if !herdr.HasCode(err, herdr.CodeTimeout) || ctx.Err() != nil || !time.Now().Before(deadline) {
			return err
		}
	}
}

// launchEnded returns errEnded once task id has been stopped or failed, for
// the launch steps that wait on herdr and cannot see it end.
func (r *Runner) launchEnded(id string) error {
	if cur, err := r.Store.Get(id); err == nil && cur.Status.Terminal() {
		return errEnded
	}
	return nil
}

// dialogPollEvery is how often waitForHuman reads the screen while a
// dialog stays on it.
const dialogPollEvery = time.Second

// waitScreenClears reads the screen until dialog d is gone from it, up to
// deadline, or until task id ends. A read error counts as gone: the next
// dialog round reads again.
func (r *Runner) waitScreenClears(ctx context.Context, id, pane string, d harness.Dialog, deadline time.Time) error {
	for range int(dialogAnswerTimeout / dialogPollEvery) {
		screen, err := r.Herdr.PaneRead(ctx, pane, 40)
		if err != nil || !harness.Shows(screen, d) {
			return nil
		}
		if err := r.launchEnded(id); err != nil {
			return err
		}
		if _, err := r.Herdr.AgentGet(ctx, pane); isGone(err) {
			return fmt.Errorf("the agent exited at the %s dialog", d.Name)
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return fmt.Errorf("no answer to the %s dialog", d.Name)
		}
		r.Sleep(dialogPollEvery)
	}
	return fmt.Errorf("no answer to the %s dialog", d.Name)
}

// errorLine returns the first "Error:" line on screen.
func errorLine(screen string) string {
	for line := range strings.SplitSeq(screen, "\n") {
		if l := strings.TrimSpace(line); strings.HasPrefix(l, "Error:") {
			return l
		}
	}
	return ""
}

func startedLine(t *task.Task, spec task.AgentSpec, setup *setupResult, scope string) string {
	parts := []string{t.ID + " started", string(spec.Harness)}
	if t.Worktree != nil && t.Worktree.Path != "" {
		parts = append(parts, "worktree "+t.Worktree.Branch+" at "+t.Worktree.Path)
	}
	if setup != nil && setup.Failed == "" {
		parts = append(parts, setup.summary())
	}
	if scope != "" {
		parts = append(parts, scope)
	}
	if adapter, ok := adapterOf(t); ok && adapter.NeedsGateConfirmation() && !InputLocked(t) {
		parts = append(parts, "input open (prompt gate unconfirmed or disabled)")
	} else if t.InputLocked && !InputLocked(t) {
		name := string(spec.Harness)
		parts = append(parts, fmt.Sprintf("input open (%s cannot lock it yet)", strings.ToUpper(name[:1])+name[1:]))
	}
	if t.MCP {
		parts = append(parts, "mcp: on")
	}
	parts = append(parts, fmt.Sprintf("tab %q", t.ID+" · "+t.Title))
	return strings.Join(parts, " · ")
}
