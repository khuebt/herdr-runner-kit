// Package runner creates, launches and controls runners: one agent in one
// herdr tab working on one task.
package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/khuebt/herdr-runner-kit/internal/config"
	"github.com/khuebt/herdr-runner-kit/internal/harness"
	"github.com/khuebt/herdr-runner-kit/internal/herdr"
	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
	"github.com/khuebt/herdr-runner-kit/internal/telegram"
)

// LaunchBudget is how long a launch may take before the backstop treats a
// task stuck in "starting" as failed.
const LaunchBudget = 2 * time.Minute

// maxHoldReason bounds a hold reason, which shows in news lines.
const maxHoldReason = 200

// ErrInsideRunner is returned when spawn runs inside a runner.
var ErrInsideRunner = errors.New("runners cannot spawn runners")

// Runner holds what every runner command needs.
type Runner struct {
	Store  *state.Store
	Config config.Config
	Herdr  *herdr.Client
	// Bin is the absolute path of this binary, used by hooks and the
	// report contract.
	Bin string
	// Getenv reads the caller's environment.
	Getenv func(string) string
	// StartLauncher starts the detached launcher for a task and returns its
	// pid.
	StartLauncher func(id string) (int, error)
	// StartAfter starts the detached follow-up of a report.
	StartAfter func(id string) error
	// StartUsage starts the detached reader of a task's usage, which waits
	// for the agent to write its turn.
	StartUsage func(id string) error
	// StartAPIRetry starts the detached continue of a runner whose turn ended
	// on an API error.
	StartAPIRetry func(id string) error
	// Notify hands a news event to the detached Telegram notifier.
	Notify func(ev state.Event)
	// Telegram sends notifications in the notifier process.
	Telegram *telegram.Client
	// Sleep pauses between polls; tests replace it.
	Sleep func(time.Duration)
	// ProcTable lists the machine's processes, so a close can name the
	// ones a runner left running. Nil skips that check.
	ProcTable func(context.Context) ([]proc, error)
	// ProcEnv returns a process's environment as NUL-separated KEY=VALUE
	// entries, so a close finds the processes a runner started that left
	// its process tree. Nil, or an error, leaves only the tree.
	ProcEnv func(pid int) ([]byte, error)
	// EnterScope moves agent, and the processes children lists, into a new
	// memory-capped systemd scope named unit. Nil starts agents where herdr
	// puts them.
	EnterScope func(ctx context.Context, unit string, agent int, children func() []int) (Scope, error)
	// LookPath finds a command on PATH; the default reviewer goes by what is installed.
	LookPath func(string) (string, error)
}

// New returns a Runner for the real environment.
func New(store *state.Store, cfg config.Config, bin string) *Runner {
	r := &Runner{
		Store: store, Config: cfg, Herdr: herdr.New(), Telegram: telegram.New(),
		Bin: bin, Getenv: os.Getenv, Sleep: time.Sleep, ProcTable: psTable, ProcEnv: procEnviron,
		LookPath:   exec.LookPath,
		EnterScope: SystemScope(cfg.RunnerMemoryMax, runtime.GOOS),
	}
	r.Notify = r.startDetachedNotify
	r.StartLauncher = func(id string) (int, error) { return r.startDetached(id, "__launch", "launch.log") }
	r.StartAfter = func(id string) error {
		_, err := r.startDetached(id, "__after", "after.log")
		return err
	}
	r.StartUsage = func(id string) error {
		_, err := r.startDetached(id, "__usage", "usage.log")
		return err
	}
	r.StartAPIRetry = func(id string) error {
		_, err := r.startDetached(id, "__api-retry", "api-retry.log")
		return err
	}
	return r
}

// SpawnOptions are the spawn command's inputs. Empty fields take the kind's
// defaults.
type SpawnOptions struct {
	Kind     string
	Agent    string
	Worktree *bool
	Base     string
	Skill    string
	After    []string
	Gate     task.Gate
	Cwd      string
	Title    string
	Owner    string
	Prompt   string
	// ClaudeConfig is the Claude config folder of a Claude runner, as a path
	// or a bare name such as claude2. Empty means the main session's.
	ClaudeConfig string
	// Branch names the worktree branch, following the repository's own
	// convention. Empty means prefix + "<id>-<slug>".
	Branch string
	// BranchTitle is the text the slug of the default branch comes from.
	// Empty means the title.
	BranchTitle string
	// Language overrides the configured report language.
	Language string
	// Project names the registered project the task works for. Empty means
	// the project whose folder holds Cwd, if any. A project task runs in
	// the project's folder by default and reports to its project owner.
	Project string
	// Stage is the project stage the task runs; it needs a project.
	Stage string
	// Ticket is the ticket key, such as ABC-123, the runner's commits
	// carry; it needs a project. Empty means the key the project's process
	// standard records for Stage, and none for a task without a stage.
	Ticket string
	// Node is the plan node the task runs, recorded with the task so a
	// later run finds it even when the spawn is cut short.
	Node *task.Node
	// Keep holds the runner's tab open after the task finishes, so gc
	// leaves it.
	Keep bool
	// MCP keeps the user's MCP servers in the runner, as the kind's mcp
	// does.
	MCP bool
	// Reason says why a task with the human gate waits, such as the
	// dependency it needs. Only a release that names the task opens it.
	Reason string
	// Plan is the absolute folder of the AgentKit plan the task runs a
	// phase of, and Phase that phase's number.
	Plan  string
	Phase int
	// CheckoutOf is the plan task whose worktree the task works in. It
	// implies no worktree of the task's own.
	CheckoutOf string
	// Review marks a review task, FixupOf a plan's fixup task after the
	// review it names.
	Review  *task.Review
	FixupOf string
	// Warn receives non-fatal warnings about the project registry or owner.
	Warn func(string)
}

// Spawn records a task and, unless it waits on other tasks or on a human,
// starts a detached launcher. It returns quickly: the agent starts in the
// background and reports its progress as events.
func (r *Runner) Spawn(ctx context.Context, o SpawnOptions) (*task.Task, error) {
	if r.insideRunner() {
		return nil, ErrInsideRunner
	}
	t, caller, err := r.newTask(ctx, o)
	if err != nil {
		return nil, err
	}
	pending, err := r.pendingParents(t.After)
	if err != nil {
		return nil, err
	}
	// Cleanup deletes a branch under this lock once no waiting task starts
	// from it, so the base read here still exists when the task is written.
	var taken string
	if err := func() error {
		unlock, err := r.Store.Lock(branchBaseLock)
		if err != nil {
			return err
		}
		defer unlock()
		base := o.Base
		if len(t.After) > 0 && len(pending) == 0 {
			var parentBase string
			t.Inputs, parentBase, err = r.parentInputs(ctx, t.After)
			if errors.Is(err, errParentBranchGone) && (base != "" || !t.UseWorktree) {
				err = nil // the child does not start from that branch
			}
			if err != nil {
				return err
			}
			if base == "" {
				base = parentBase
			}
		}
		if base == "" && t.UseWorktree && len(pending) == 0 {
			base = defaultBase(ctx, t.RepoRoot)
		}
		// The owner's first wait must see this task's events. A project
		// task's news reaches the caller's wait too, so its cursor starts
		// here as well.
		for _, owner := range []string{t.Owner, caller} {
			if err := r.Store.InitCursor(state.CursorName(owner)); err != nil {
				return err
			}
		}
		// A labelled main that has not attached the project is told that the
		// main of the project's repository gets the news, so that main's
		// first wait must see it too. Its cursor is another main's, so a
		// damaged one does not stop this spawn.
		if main, isMain := MainOwner(r.Store, r.Getenv); isMain {
			name, ok := strings.CutPrefix(t.Owner, task.ProjectOwner(""))
			if _, label := task.SplitOwner(main); ok && label != "" && !slices.Contains(r.Store.MainProjects(main), name) {
				if root := r.projectRepository(ctx, t.Owner); root != "" {
					_ = r.Store.InitCursor(state.CursorName(root))
				}
			}
		}
		// The first write holds the worktree, so a parent's follow-up that
		// finds the task always sees where it runs.
		return r.Store.CreateWith(t, func(t *task.Task) {
			if !t.UseWorktree {
				return
			}
			branch := o.Branch
			if branch == "" {
				branch = BranchName(r.Config.WorktreeBranchPrefix, t.ID, cmp.Or(o.BranchTitle, t.Title))
			}
			t.Worktree = &task.Worktree{Branch: branch, Base: base, BranchCreated: new(false)}
			if BranchExists(ctx, t.RepoRoot, branch) {
				taken = branch
				t.Status, t.Error, t.FinishedAt = task.Failed, fmt.Sprintf("branch %s already exists", branch), time.Now().UTC()
			}
		})
	}(); err != nil {
		return nil, err
	}
	if taken != "" {
		r.emit(t, "failed", t.Error, "")
		return nil, takenBranchError(ctx, t.RepoRoot, taken)
	}

	switch {
	case len(pending) > 0:
		r.emit(t, "queued", "waits for "+strings.Join(pending, ", "), "")
		// A parent that finished since pendingParents looked may have
		// listed its waiting tasks before this one existed, so settle it
		// here too. Both moves are guarded: whichever comes second changes
		// nothing, and the sweep retries an error.
		_ = r.Settle(ctx, t.ID)
		return r.Store.Get(t.ID)
	case t.Gate == task.GateHuman:
		t, _, err = r.Store.SetStatus(t.ID, task.Held, task.Queued)
		if err == nil {
			r.emit(t, "held", task.HeldSummary(t), "")
		}
		return t, err
	}
	return r.StartLaunch(t.ID)
}

// StartLaunch moves a task to "starting" and hands it to a detached launcher.
func (r *Runner) StartLaunch(id string) (*task.Task, error) {
	t, changed, err := r.beginLaunch(id, nil)
	if err != nil {
		return nil, err
	}
	if !changed {
		return t, fmt.Errorf("%s is %s, not ready to launch", id, t.Status)
	}
	return r.startLauncher(id)
}

// startLauncher hands a task that just moved to starting to a detached
// launcher.
func (r *Runner) startLauncher(id string) (*task.Task, error) {
	pid, err := r.StartLauncher(id)
	if err != nil {
		r.fail(id, "start launcher: "+err.Error())
		return nil, fmt.Errorf("start launcher: %w", err)
	}
	return r.Store.Update(id, func(t *task.Task) error {
		t.LauncherPID = pid
		return nil
	})
}

// beginLaunch moves a queued or held task to starting, applying mutate in
// the same write, and emits spawned. changed is false when another process
// already moved it.
func (r *Runner) beginLaunch(id string, mutate func(*task.Task)) (*task.Task, bool, error) {
	t, changed, err := r.Store.Transition(id, task.Starting, []task.Status{task.Queued, task.Held}, func(t *task.Task) {
		t.LaunchDeadline = time.Now().UTC().Add(LaunchBudget)
		if mutate != nil {
			mutate(t)
		}
	})
	if err == nil && changed {
		r.emit(t, "spawned", t.Title, "")
	}
	return t, changed, err
}

// newTask builds the task from the options, and returns it with the owner
// of the main session that called spawn.
func (r *Runner) newTask(ctx context.Context, o SpawnOptions) (*task.Task, string, error) {
	if strings.TrimSpace(o.Prompt) == "" && strings.TrimSpace(o.Skill) == "" {
		return nil, "", errors.New("a prompt or --skill is required")
	}
	kindName := o.Kind
	if kindName == "" {
		kindName = r.Config.DefaultKind
	}
	kind, ok := r.Config.Kinds[kindName]
	if !ok {
		return nil, "", fmt.Errorf("unknown kind %q", kindName)
	}
	agent := kind.Agent
	if o.Agent != "" {
		agent = o.Agent
	}
	spec, err := task.ParseAgentSpec(agent)
	if err != nil {
		return nil, "", err
	}
	// The main session may run with CLAUDE_CONFIG_DIR=~/.claude; store it as
	// Claude's default, as --claude-config does.
	configDir := harness.DefaultClaudeConfigDir(r.Getenv("CLAUDE_CONFIG_DIR"))
	if o.ClaudeConfig != "" {
		if spec.Harness != task.Claude {
			return nil, "", fmt.Errorf("--claude-config needs a Claude runner, not %s", spec.Harness)
		}
		if configDir, err = ClaudeConfigDir(o.ClaudeConfig); err != nil {
			return nil, "", err
		}
	}
	gate := o.Gate
	if gate == "" {
		gate = task.GateAuto
	}
	if !gate.Valid() {
		return nil, "", fmt.Errorf("invalid gate %q: want auto or human", gate)
	}
	reason := strings.Join(strings.Fields(o.Reason), " ")
	if reason != "" && gate != task.GateHuman {
		return nil, "", errors.New("--reason goes only with --gate human")
	}
	if n := utf8.RuneCountInString(reason); n > maxHoldReason {
		return nil, "", fmt.Errorf("--reason has %d characters; keep it under %d", n, maxHoldReason+1)
	}
	workspace := r.Getenv("HERDR_WORKSPACE_ID")
	if r.Getenv("HERDR_ENV") != "1" || workspace == "" {
		return nil, "", errors.New("spawn must run inside a herdr pane, so runners can open next to it")
	}

	wd, err := os.Getwd()
	if err != nil {
		return nil, "", err
	}
	var project state.Project
	if o.Project != "" {
		if project, err = r.Store.ProjectByName(o.Project); err != nil {
			return nil, "", err
		}
		if project.Reserved {
			return nil, "", fmt.Errorf("project %s is still being set up; if hrk new was interrupted, drop it with: hrk project forget %s, then run new again", project.Name, project.Name)
		}
	}
	cwd := o.Cwd
	switch {
	case cwd != "":
	case project.Path != "":
		cwd = project.Path
	default:
		cwd = wd
	}
	if cwd, err = filepath.Abs(cwd); err != nil {
		return nil, "", err
	}
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		return nil, "", fmt.Errorf("cwd %s is not a directory", cwd)
	}
	root := RepoRoot(ctx, cwd)
	// A linked worktree belongs to the project of its main repository.
	home := cwd
	if root != "" {
		home = root
	}
	found, ok, err := r.Store.ProjectFor(home)
	switch {
	case err != nil && project.Name != "":
		return nil, "", err
	case err != nil:
		// Only project tasks need the registry; any other task starts as if
		// no project were registered.
		if o.Warn != nil {
			o.Warn(fmt.Sprintf("warning: %v; spawning as if no project were registered", err))
		}
		ok = false
	}
	switch {
	case project.Name == "" && ok:
		project = found
	case project.Name != "" && (!ok || found.Name != project.Name):
		return nil, "", fmt.Errorf("cwd %s is outside project %s (%s)", cwd, project.Name, project.Path)
	}
	stage := strings.TrimSpace(o.Stage)
	if stage != "" && project.Name == "" {
		return nil, "", errors.New("--stage needs a project task")
	}
	ticket, err := ticketOption(o.Ticket, project.Name)
	if err != nil {
		return nil, "", err
	}
	useWorktree := kind.Worktree && root != ""
	if o.Worktree != nil {
		useWorktree = *o.Worktree
	}
	if o.CheckoutOf != "" {
		if o.Base != "" || o.Branch != "" || (o.Worktree != nil && *o.Worktree) {
			return nil, "", errors.New("a task working in another task's checkout takes no worktree, --base or --branch")
		}
		if _, err := r.Store.Get(o.CheckoutOf); err != nil {
			return nil, "", fmt.Errorf("checkout of %s: %w", o.CheckoutOf, err)
		}
		useWorktree = false
	}
	if useWorktree && root == "" {
		return nil, "", fmt.Errorf("--worktree needs a git repository, and %s is not in one", cwd)
	}
	if o.Base != "" && !useWorktree {
		return nil, "", errors.New("--base needs a worktree task")
	}
	if o.Branch != "" {
		if !useWorktree {
			return nil, "", errors.New("--branch needs a worktree task")
		}
		if exec.CommandContext(ctx, "git", "check-ref-format", "--branch", o.Branch).Run() != nil {
			return nil, "", fmt.Errorf("invalid branch name %q", o.Branch)
		}
		// Refused before the task is recorded, so no failed task or news
		// line is left behind.
		if BranchExists(ctx, root, o.Branch) {
			return nil, "", takenBranchError(ctx, root, o.Branch)
		}
	}
	language := r.Config.Language
	if l := strings.TrimSpace(o.Language); l != "" {
		language = l
	}
	if err := config.CheckLanguage(language); err != nil {
		return nil, "", fmt.Errorf("--language: %w", err)
	}
	caller, isMain := MainOwner(r.Store, r.Getenv)
	if caller == "" {
		caller = CallerOwner(ctx, wd)
	}
	// A labelled main's own spawn in a project's repository stays a project
	// task but reports to that main, not to every main the project reaches;
	// an explicit --project still reports to the project.
	_, label := task.SplitOwner(caller)
	owner := o.Owner
	switch {
	case owner != "":
		if owner, err = r.checkOwner(ctx, owner, o.Warn); err != nil {
			return nil, "", err
		}
	case project.Name != "" && (o.Project != "" || !isMain || label == ""):
		owner = task.ProjectOwner(project.Name)
	default:
		owner = caller
	}
	// A labelled main hears of a project's task only once it attached the
	// project, so it is told where the news goes.
	if name, ok := strings.CutPrefix(owner, task.ProjectOwner("")); ok && isMain && label != "" && o.Warn != nil {
		if attached := r.Store.MainProjects(caller); !slices.Contains(attached, name) {
			o.Warn(fmt.Sprintf("note: this task reports to %s, which this main has not attached, so the main of %s gets its news; "+
				"to get it here, run hrk main --project %s (the list replaces the attached projects)",
				owner, cmp.Or(r.projectRepository(ctx, owner), "that project's repository"), strings.Join(append(attached, name), " --project ")))
		}
	}
	// Whoever the task reports to, a session that no hook serves never learns
	// of it.
	if !isMain && o.Warn != nil && r.unservedClaudeSession() {
		o.Warn("warning: this Claude session is not a registered main, so news from this task will not reach it; " +
			"restart it with hrk main --exec --resume, or run hrk wait in the background")
	}
	title := strings.TrimSpace(o.Title)
	if title == "" {
		title = TitleFrom(o.Prompt)
	}
	if title == "" {
		title = strings.TrimLeft(o.Skill, "/$")
	}
	after := make([]string, 0, len(o.After))
	for _, a := range o.After {
		id, _, err := task.ParseID(a)
		if err != nil {
			return nil, "", err
		}
		after = append(after, id)
	}
	if o.Owner != "" {
		caller = owner
	}
	return &task.Task{
		Kind: kindName, Agent: spec.String(), Prompt: o.Prompt, Skill: o.Skill, Title: title,
		Cwd: cwd, Owner: owner, RepoRoot: root, UseWorktree: useWorktree, After: after, Gate: gate, HoldReason: reason,
		MainWorkspace: workspace, ClaudeConfigDir: configDir, Language: language,
		Project: project.Name, Stage: stage, Ticket: ticket, Node: o.Node, Keep: o.Keep,
		Plan: o.Plan, Phase: o.Phase, CheckoutOf: o.CheckoutOf, Review: o.Review, FixupOf: o.FixupOf,
		InputLocked: r.Config.RunnerInput == config.InputLocked, MCP: o.MCP || kind.MCP,
		// Queued until spawn decides: a task with no pending parents moves on
		// to held or starting at once.
		Status: task.Queued,
	}, caller, nil
}

// ClaudeConfigDir resolves a --claude-config value: a path, or a bare name
// such as claude2 for ~/.claude2. The folder must exist. ~/.claude resolves to
// "": Claude keeps that default account in ~/.claude.json, and setting
// CLAUDE_CONFIG_DIR=~/.claude would point it at ~/.claude/.claude.json.
func ClaudeConfigDir(s string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch {
	case strings.HasPrefix(s, "~/"):
		s = filepath.Join(home, s[2:])
	case !strings.ContainsRune(s, filepath.Separator):
		s = filepath.Join(home, "."+strings.TrimPrefix(s, "."))
	}
	dir, err := filepath.Abs(s)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("claude config %s is not a directory", dir)
	}
	return harness.DefaultClaudeConfigDir(dir), nil
}

// pendingParents returns the --after tasks that are not done yet. A parent
// that failed or was stopped can never unblock its child, so it is an error.
func (r *Runner) pendingParents(after []string) ([]string, error) {
	var pending []string
	for _, id := range after {
		p, err := r.Store.Get(id)
		if err != nil {
			return nil, err
		}
		switch p.Status {
		case task.Done:
		case task.Failed, task.Stopped:
			return nil, fmt.Errorf("--after %s: that task is %s", id, p.Status)
		default:
			pending = append(pending, id)
		}
	}
	return pending, nil
}

// startDetached runs `<bin> <verb> <id>` in its own session with every
// stream redirected to the task's log, so neither the command nor its caller
// waits for it.
func (r *Runner) startDetached(id, verb, logName string) (int, error) {
	logPath := filepath.Join(r.Store.TaskDir(id), logName)
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer func() { _ = logFile.Close() }()
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		return 0, err
	}
	defer func() { _ = devNull.Close() }()
	cmd := exec.Command(r.Bin, verb, id)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devNull, logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

// emit appends an event for t. Event loss is reported but never fatal,
// because the task file already holds the state.
func (r *Runner) emit(t *task.Task, typ, summary, question string) {
	ev := state.Event{Task: t.ID, Owner: t.Owner, Type: typ, Status: t.Status, Summary: summary, Question: question, Attempt: eventAttempt(t)}
	if err := r.record(ev); err != nil {
		fmt.Fprintf(os.Stderr, "hrk: %s: write event: %v\n", t.ID, err)
	}
}

// fail marks a task failed with reason, emits the failed event and settles
// what waits on it. It returns the failed task, and false when the task was
// already finished or could not be read.
func (r *Runner) fail(id, reason string) (*task.Task, bool) {
	t, changed, err := r.Store.Transition(id, task.Failed, nil, func(t *task.Task) { t.Error = reason })
	if err != nil || !changed {
		return nil, false
	}
	r.emit(t, "failed", reason, "")
	r.ended(t)
	return t, true
}

// MainOwnerEnv names the variable hrk main --exec sets to the owner of the
// main session it starts.
const MainOwnerEnv = "HRK_MAIN_OWNER"

// MainHarnessEnv names the harness selected by hrk main.
const MainHarnessEnv = "HRK_MAIN_HARNESS"

// MainOwner resolves the fixed owner of a verified main session, including
// when its shell runs in another folder. The bool reports whether it is a main.
func MainOwner(s *state.Store, getenv func(string) string) (string, bool) {
	sessionID := getenv("CLAUDE_CODE_SESSION_ID")
	if InsideRunner(getenv, sessionID, s) {
		return "", false
	}
	if MainProcessPID(getenv, sessionID, s) == 0 {
		if harness.MainUsesExtension(task.Harness(getenv(MainHarnessEnv))) {
			return "", false
		}
		if CanUseRecordedMain(getenv, sessionID, s) {
			owner := s.MainSessionOwner(sessionID)
			if owner != "" || s.IsMainSession(sessionID) {
				return owner, true
			}
		}
		// A main Claude parked as a background job: same main, new session.
		// The job's HRK_MAIN* variables are the daemon's, not the main's, so
		// the checks above do not hold for it and nothing there is trusted.
		if parked := ParkedMainOf(getenv, sessionID, s); parked != "" {
			return cmp.Or(s.MainSessionOwner(sessionID), s.MainSessionOwner(parked)), true
		}
		return "", false
	}
	if harness.MainUsesExtension(task.Harness(getenv(MainHarnessEnv))) {
		return getenv(MainOwnerEnv), true
	}
	return cmp.Or(s.MainSessionOwner(sessionID), getenv(MainOwnerEnv)), true
}

// unservedClaudeSession reports whether the process runs inside a Claude
// session that no news hook serves: it is no runner and no main of an
// extension harness, and MainOwner did not take it for a main.
func (r *Runner) unservedClaudeSession() bool {
	return r.Getenv("CLAUDE_CODE_SESSION_ID") != "" && !r.insideRunner() &&
		!harness.MainUsesExtension(task.Harness(r.Getenv(MainHarnessEnv)))
}

// checkOwner returns the owner an explicit --owner names: a registered
// project's project:<name>, or the owner of a main session in the folder an
// absolute path names, with the label of a labelled main (<label>@<path>) kept. An
// unrecorded folder warns; invalid forms are refused before the task is
// recorded.
func (r *Runner) checkOwner(ctx context.Context, owner string, warn func(string)) (string, error) {
	if name, ok := strings.CutPrefix(owner, task.ProjectOwner("")); ok {
		if _, err := r.Store.ProjectByName(name); err != nil {
			return "", fmt.Errorf("--owner %s: %w", owner, err)
		}
		return owner, nil
	}
	if root, label := task.SplitOwner(owner); filepath.IsAbs(root) {
		if info, err := os.Stat(root); err == nil && info.IsDir() {
			owner = CallerOwner(ctx, filepath.Clean(root))
			if label != "" {
				owner = task.LabelOwner(owner, label)
			}
			for _, main := range r.Store.MainSessions() {
				if main.Owner == owner {
					return owner, nil
				}
			}
			projects, _ := r.Store.Projects()
			for _, project := range projects {
				if !project.Reserved && project.Path == owner {
					return owner, nil
				}
			}
			if warn != nil {
				warn(fmt.Sprintf("warning: --owner %s has no recorded main session or project; its news may have no session to receive it", owner))
			}
			return owner, nil
		}
	}
	return "", fmt.Errorf("--owner %q names no main session or project; pass the absolute path of a main session's folder, <label>@<path> for a labelled main, or project:<name> of a registered project, or leave it out to report to this main session", owner)
}

// projectRepository is the owner of the main session working in the
// repository of the registered project owner reports to, or "" when owner
// is no project's.
func (r *Runner) projectRepository(ctx context.Context, owner string) string {
	name, ok := strings.CutPrefix(owner, task.ProjectOwner(""))
	if !ok {
		return ""
	}
	p, err := r.Store.ProjectByName(name)
	if err != nil || p.Reserved {
		return ""
	}
	return CallerOwner(ctx, p.Path)
}

// CallerOwner names the main session working in dir: its main repository
// root, so a linked worktree reports to the repository's main session, else
// its git top-level, or dir itself outside a repository.
func CallerOwner(ctx context.Context, dir string) string {
	if root := RepoRoot(ctx, dir); root != "" {
		return root
	}
	if top := Toplevel(ctx, dir); top != "" {
		return top
	}
	return dir
}

// ticketOption checks spawn's --ticket for a task of project name: a
// ticket key such as ABC-123, which only a project task's rules carry.
func ticketOption(ticket, name string) (string, error) {
	ticket = strings.TrimSpace(ticket)
	switch {
	case ticket == "":
		return "", nil
	case !project.IsTicketKey(ticket):
		return "", fmt.Errorf("--ticket %q is not a ticket key such as ABC-123", ticket)
	case name == "":
		return "", errors.New("--ticket needs a project task: pass --project")
	}
	return ticket, nil
}
