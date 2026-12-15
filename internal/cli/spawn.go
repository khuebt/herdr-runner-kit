package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

func newSpawnCommand() *cobra.Command {
	var o runner.SpawnOptions
	var worktree, noWorktree bool
	var gate string
	var stdin, review bool
	cmd := &cobra.Command{
		Use:     "spawn [flags] -- <prompt> | spawn [flags] --stdin",
		Aliases: []string{"run"},
		Short:   "Start a runner for a task and return at once",
		Long: "spawn records a task and opens a runner for it in a new herdr tab, or in a " +
			"new worktree workspace. It returns before the agent is ready; progress " +
			"arrives as events that `wait` reports.",
		Example: `  hrk spawn --kind research -- "Compare fsnotify and polling for our wait loop"
  hrk spawn --skill ak:cook -- plans/260101-auth/plan.md
  hrk spawn --after t3 --agent codex::high -- "Add tests for the new parser"`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if worktree && noWorktree {
				return fmt.Errorf("--worktree and --no-worktree are mutually exclusive")
			}
			if worktree || noWorktree {
				o.Worktree = &worktree
			}
			o.Gate = task.Gate(gate)
			var err error
			if o.Prompt, err = promptText(cmd, args, stdin); err != nil {
				return err
			}
			r, err := openRunner()
			if err != nil {
				return err
			}
			o.Warn = func(line string) { fmt.Fprintln(cmd.ErrOrStderr(), line) }
			var flag *bool
			if cmd.Flags().Changed("review") {
				flag = &review
			}
			return spawnTask(cmd.Context(), r, o, flag, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Kind, "kind", "", "task kind, which selects the default agent and worktree (see docs/config.md)")
	f.StringVar(&o.Agent, "agent", "", "agent spec harness[:model[:effort]], overriding the kind's default")
	f.BoolVar(&worktree, "worktree", false, "run in a new git worktree")
	f.BoolVar(&noWorktree, "no-worktree", false, "run in the current folder")
	f.StringVar(&o.Branch, "branch", "", "name of the new worktree branch, following the repository's convention (default hrk/<id>-<slug>)")
	f.StringVar(&o.Base, "base", "", "git ref the worktree branch starts from (default: the branch of a single worktree parent with --after, else origin's default branch such as origin/main, else local main or master, else HEAD); the new branch gets no upstream")
	f.StringVar(&o.Skill, "skill", "", "skill to invoke, such as ak:cook; rendered per harness")
	f.StringSliceVar(&o.After, "after", nil, "start only when these tasks are done")
	f.StringVar(&gate, "gate", "auto", "auto starts on its own; human waits for `release`")
	f.StringVar(&o.Reason, "reason", "", "with --gate human: why the task waits, such as the dependency D2 it needs; only a release that names the task opens it")
	f.StringVar(&o.ClaudeConfig, "claude-config", "", "Claude config folder of a Claude runner, as a path or a name such as claude2 for ~/.claude2 (default: the main session's)")
	f.StringVar(&o.Language, "language", "", "language of the runner's report summaries and questions, such as Vietnamese (default: the config's language)")
	f.BoolVar(&o.MCP, "mcp", false, "keep the user's MCP servers in a Claude runner, which starts without them by default")
	f.StringVar(&o.Cwd, "cwd", "", "folder the task works in (default: current folder)")
	f.StringVar(&o.Title, "title", "", "short title (default: from the prompt)")
	f.BoolVar(&stdin, "stdin", false, "read the prompt from stdin")
	f.StringVar(&o.Ticket, "ticket", "", "ticket key the runner's commits carry, such as ABC-123, placed as the project's commit.format says; needs a project task (default: none for a task without a stage)")
	f.StringVar(&o.Project, "project", "", "registered project the task works for; it runs in the project's folder and reports to project:<name> (default: the project holding --cwd, if any)")
	f.BoolVar(&review, "review", false, "chain a read-only review runner on another harness after this flow or code task (default: the kind's review)")
	f.StringVar(&o.Owner, "owner", "", "main session the task reports to: the absolute path of its folder, <label>@<path> for a main started with hrk main --name, or project:<name> (default: this main session, else the main repository of the current folder, even from a linked worktree, or project:<name> for a project task, unless a labelled main spawns it without --project)")
	return cmd
}

// spawnTask spawns o and, when the kind or flag asks, the review runner
// queued after it, printing one line per task.
func spawnTask(ctx context.Context, r *runner.Runner, o runner.SpawnOptions, review *bool, out, errOut io.Writer) error {
	// The task and its review often get the same note; it is printed once.
	if warn := o.Warn; warn != nil {
		seen := map[string]bool{}
		o.Warn = func(line string) {
			if !seen[line] {
				seen[line] = true
				warn(line)
			}
		}
	}
	want, err := r.WantsReview(o.Kind, review)
	if err != nil {
		return err
	}
	t, err := r.Spawn(ctx, o)
	if err != nil {
		return err
	}
	caller, _ := runner.MainOwner(r.Store, r.Getenv)
	if _, err := fmt.Fprintln(out, ownedSpawnLine(t, otherOwner(ctx, t, caller))); err != nil {
		return err
	}
	if t.Project != "" {
		parallelNote(r.Store, t.Project, o.Warn)
		if _, err := fmt.Fprintln(errOut, writeRuleNote(t, r.WritesCode(t), liveProject(r.Store, t.Project))); err != nil {
			return err
		}
	}
	if want {
		rt, err := r.SpawnReview(ctx, runner.ReviewSpawn{Writer: t, Owner: o.Owner, Warn: o.Warn})
		if err != nil {
			return fmt.Errorf("%s started, but its review could not be queued: %w", t.ID, err)
		}
		if _, err := fmt.Fprintln(out, ownedSpawnLine(rt, otherOwner(ctx, rt, caller))); err != nil {
			return err
		}
	}
	if t.Worktree != nil && o.Branch == "" {
		recent := runner.RecentBranches(ctx, t.RepoRoot, r.Config.WorktreeBranchPrefix, t.Worktree.Branch, 5)
		if _, err := fmt.Fprintln(errOut, branchNote(t.Worktree.Branch, recent)); err != nil {
			return err
		}
		if note := patternNote(ctx, t, cmp.Or(o.BranchTitle, t.Title)); note != "" {
			_, err = fmt.Fprintln(errOut, note)
			return err
		}
	}
	return nil
}

// patternNote suggests a --branch built from the branch.pattern that the
// process standard of t's project records, t's ticket and title, or
// returns "" when there is no project or pattern, or the pattern holds
// text that is no branch pattern. It only suggests: the task keeps the
// branch it got.
func patternNote(ctx context.Context, t *task.Task, title string) string {
	if t.Project == "" {
		return ""
	}
	values, err := project.CommittedProcess(ctx, t.RepoRoot)
	// The committed file is data: free text in it never reaches the main
	// session's terminal.
	pattern := project.BranchPattern(values)
	if err != nil || pattern == "" {
		return ""
	}
	branch, needsTicket := project.SuggestBranch(pattern, t.Ticket, runner.Slug(title, 32))
	note := "note: the project's branch.pattern " + pattern + " suggests --branch " + branch
	if needsTicket {
		note += ", with the ticket key in place of the pattern's; --ticket fills it in"
	}
	return note + "."
}

// writeRuleNote tells the main session which write rule a project task got
// from its kind: code, or the docs only, which on a live project follow the
// repository's own layout.
func writeRuleNote(t *task.Task, code, live bool) string {
	if code {
		return "note: " + t.ID + " may change code (kind " + t.Kind + "), besides the project docs."
	}
	if live {
		return "note: " + t.ID + " may write only the docs its task names (kind " + t.Kind + "): files under handbook/, under docs/ or plans/ when this live repository tracks them and git does not ignore them, and the paths its process standard records; use a code, flow or fix task to change code."
	}
	return "note: " + t.ID + " may write only the handbook files its task names (kind " + t.Kind + "); use a code, flow or fix task to change code."
}

// branchNote tells the main session that a worktree task got the kit's
// default branch name, and which names the repository uses, so the next
// spawn can follow its convention with --branch.
func branchNote(branch string, recent []string) string {
	note := "note: branch " + branch + " is the kit's default"
	if len(recent) == 0 {
		return note + "."
	}
	return note + "; recent branches here: " + strings.Join(recent, ", ") +
		". Pass --branch to follow the repository's convention."
}

// liveProject reports whether project name is live; a record that cannot
// be read is not.
func liveProject(s *state.Store, name string) bool {
	rec, err := project.Load(s, name)
	return err == nil && rec.Live()
}

// parallelNote tells the main session, through warn, when more runners of
// project name are active than its record's parallelWarning. It is a note
// only: nothing is blocked.
func parallelNote(s *state.Store, name string, warn func(string)) {
	rec, err := project.Load(s, name)
	if errors.Is(err, project.ErrNoRecord) {
		return
	}
	var tasks []*task.Task
	if err == nil {
		tasks, err = s.List()
	}
	if err != nil {
		warn("note: cannot count the active runners of " + name + ": " + err.Error())
		return
	}
	if note := project.ParallelNote(rec, tasks); note != "" {
		warn(note)
	}
}

// otherOwner returns t's owner when it is not the one t's folder, or its
// project, implies, as when a main session spawns from a scratchpad, else "".
// The labelled owner of caller, the main session that spawns, counts as its
// folder's when the folder is in that main's repository, project or not.
func otherOwner(ctx context.Context, t *task.Task, caller string) string {
	folder := runner.CallerOwner(ctx, t.Cwd)
	want := folder
	if t.Project != "" {
		want = task.ProjectOwner(t.Project)
	}
	if t.Owner == want || t.Owner == caller && task.OwnerRoot(caller) == folder {
		return ""
	}
	return t.Owner
}

func spawnLine(t *task.Task) string { return ownedSpawnLine(t, "") }

// ownedSpawnLine is spawnLine naming owner, the one the task reports to,
// when it is not empty.
func ownedSpawnLine(t *task.Task, owner string) string {
	parts := []string{t.ID + " " + string(t.Status), t.Agent, t.Kind}
	if t.Worktree != nil {
		w := "worktree " + t.Worktree.Branch
		if t.Worktree.Base != "" {
			w += " from " + t.Worktree.Base
		}
		parts = append(parts, w)
	}
	if len(t.After) > 0 && t.Status == task.Queued {
		parts = append(parts, "after "+strings.Join(t.After, ","))
	}
	if t.HoldReason != "" {
		parts = append(parts, "held for: "+t.HoldReason)
	}
	if owner != "" {
		parts = append(parts, "reports to "+owner)
	}
	parts = append(parts, t.Title)
	return strings.Join(parts, " · ")
}

func newLaunchCommand() *cobra.Command {
	return &cobra.Command{
		Use:    "__launch <id>",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			r, err := openRunner()
			if err != nil {
				return err
			}
			return r.Launch(context.Background(), args[0])
		},
	}
}
