package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

func newProjectAdoptCommand() *cobra.Command {
	var o adoptRun
	cmd := &cobra.Command{
		Use:   "adopt [<path> --team solo|small|large [--name NAME]]",
		Short: "Take over a running repository that already has its own way of working, as a live project",
		Long: "A live project is a repository that already runs in production. It has no spec or " +
			"pack to approve: its own docs stand in for them, so its gates pass, and discovery " +
			"stages, change requests, gate outcomes, milestones and graduation do not apply.\n\n" +
			"adopt <path> registers the git repository at path, as project register does, unless it " +
			"is registered already, and spawns the adopt-audit runner in its main checkout. The " +
			"runner reads the facts survey and the repository's docs, runs the repository's own " +
			"checks through hrk heavy when that is safe, commits nothing, and writes audit.md and " +
			"gaps.yaml in its out folder. Import the gaps and record the user's decisions with " +
			"decide, apply them on a branch other than the base with apply, write the reverse docs " +
			"and the baseline with project run adopt-docs and adopt-baseline, then make the project " +
			"live with finish. A path named like a subcommand (facts, decide, apply, stale, finish) " +
			"is given as ./<name>.\n\n" + fetchHelp,
		Example: `  hrk project adopt ~/code/shop --team small
  hrk project adopt decide shop --import-gaps <out folder>/gaps.yaml
  printf 'A1 keep "PR into main, deploy with deploy.sh"\n' | hrk project adopt decide shop --stdin
  hrk project adopt decide shop --accept-recommended
  hrk project adopt apply shop --dry-run
  hrk project run adopt-docs --project shop
  hrk project run adopt-baseline --project shop
  hrk project adopt finish shop`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			r, err := openRunner()
			if err != nil {
				return err
			}
			o.Path = args[0]
			o.Warn = func(line string) { fmt.Fprintln(cmd.ErrOrStderr(), line) }
			return adoptRepository(cmd, r, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Team, "team", "", project.TeamHelp+"; needed unless the registered project records one")
	f.StringVar(&o.Name, "name", "", "project name of a repository not registered yet (default: the committed record's name, else the folder name)")
	f.StringVar(&o.Agent, "agent", "", "agent spec harness[:model[:effort]] of the audit runner, overriding its kind's default")
	f.StringVar(&o.Language, "language", "", "language of the audit runner's report summaries and questions")
	cmd.AddCommand(newProjectAdoptFactsCommand(), newProjectAdoptDecideCommand(), newProjectAdoptApplyCommand(),
		newProjectAdoptStaleCommand(), newProjectAdoptFinishCommand())
	return cmd
}

// adoptRun is the input of adopt <path>.
type adoptRun struct {
	Path, Name, Team, Agent, Language string
	Warn                              func(string)
}

// adoptRepository registers the repository at o.Path unless a project
// holds it already, then spawns its adoption audit runner. A registered
// project keeps its name; a team given replaces its team size, and one is
// needed while it records none. A live or graduated project, a running
// audit, a bad agent and a separate repository inside a project's folder
// are refused before anything is registered or changed.
func adoptRepository(cmd *cobra.Command, r *runner.Runner, o adoptRun) error {
	ctx, out := cmd.Context(), cmd.OutOrStdout()
	if o.Team != "" {
		if err := project.CheckTeam(o.Team); err != nil {
			return err
		}
	}
	stage, err := project.LoadStage(project.AdoptAuditStage)
	if err != nil {
		return err
	}
	if _, err := stageHarness(r, stage, o.Agent); err != nil {
		return err
	}
	dir, err := state.CanonicalPath(o.Path)
	if err != nil {
		return err
	}
	p, registered, err := r.Store.ProjectFor(dir)
	if err != nil {
		return err
	}
	if registered {
		if err := adoptRegistered(ctx, r.Store, p, dir, o, out); err != nil {
			return err
		}
	} else {
		if o.Team == "" {
			return fmt.Errorf("give the team size with --team: %s", project.TeamHelp)
		}
		var rec project.Record
		if p, rec, err = project.Register(ctx, r.Store, dir, o.Name, "", o.Team); err != nil {
			return err
		}
		fmt.Fprintf(out, "registered %s at %s (%s, %s track); its runners report to %s\n",
			p.Name, p.Path, rec.Type, rec.Track, task.ProjectOwner(p.Name))
		if err := hintAttach(cmd, r.Store, p.Name); err != nil {
			return err
		}
	}
	t, err := runStage(ctx, r, stageRun{
		Project: p.Name, Stage: project.AdoptAuditStage, Cwd: p.Path,
		Agent: o.Agent, Language: o.Language, Warn: o.Warn,
	})
	if err != nil {
		return err
	}
	fmt.Fprintln(out, spawnLine(t))
	_, err = fmt.Fprintf(out, "next: when %s reports done, read its audit.md, then import its gaps: %s\n",
		t.ID, project.ImportGapsCommand(p.Name, filepath.Join(r.OutDir(t.ID), project.GapsFile)))
	return err
}

// adoptRegistered checks registered project p, which holds dir, before
// its audit: dir is in p's own repository, p is set up, not live or
// graduated and has no audit running, the name given is its own, and its
// team size is recorded, from o.Team when given, which it records last.
func adoptRegistered(ctx context.Context, s *state.Store, p state.Project, dir string, o adoptRun, out io.Writer) error {
	if p.Reserved {
		return fmt.Errorf("project %s is still being set up", p.Name)
	}
	if dir != p.Path {
		top, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel").Output()
		if err != nil {
			return fmt.Errorf("%s is not a git repository", dir)
		}
		if canon, err := state.CanonicalPath(strings.TrimSpace(string(top))); err != nil || canon != p.Path {
			return fmt.Errorf("%s is a git repository of its own inside project %s (%s); the kit registers no repository inside another project's folder", dir, p.Name, p.Path)
		}
	}
	if o.Name != "" && o.Name != p.Name {
		return fmt.Errorf("%s is registered as %s already; drop --name, or forget it first: hrk project forget %s", p.Path, p.Name, p.Name)
	}
	rec, err := project.Load(s, p.Name)
	if err != nil {
		return err
	}
	if err := project.RefuseAdoptionDone(rec); err != nil {
		return err
	}
	if err := project.CheckNoAudit(s, p.Name); err != nil {
		return err
	}
	switch {
	case o.Team != "" && o.Team != rec.Team:
		if _, err := project.SetTeam(s, p.Name, o.Team); err != nil {
			return err
		}
	case o.Team == "" && rec.Team == "":
		return fmt.Errorf("%s records no team size; give it with --team: %s", p.Name, project.TeamHelp)
	}
	_, err = fmt.Fprintf(out, "%s is registered already at %s\n", p.Name, p.Path)
	return err
}

func newProjectAdoptDecideCommand() *cobra.Command {
	var flagName, by string
	var stdin, accept bool
	var gapsFile string
	cmd := &cobra.Command{
		Use:   "decide [name] (--import-gaps FILE | --stdin | --accept-recommended)",
		Short: "Import the adoption audit's gaps, and record the user's decision on each",
		Long: "--import-gaps reads the gaps.yaml the adopt-audit runner wrote and records its gaps " +
			"in the project record, replacing the ones imported before; a decision recorded for a " +
			"gap the new file holds unchanged is kept. A file in an adopt-audit runner's out folder, or " +
			"one its report names, counts as that runner's latest report; status and finish ask for " +
			"a new import after a later report or a newer audit. It takes no other flag, so the gaps " +
			"are read before they are decided.\n\n" +
			"--stdin reads one decision per line: `A1 keep|move|skip \"<value>\"`. The value is what " +
			"to record for the gap; it goes through the checks of process set, so one that looks " +
			"like a secret is refused, and one for a gap whose area is a process key must suit that " +
			"key. Without a value, choosing the recommended option records the audit's proposed value, " +
			"another option none, and an empty value records nothing for the gap; skip takes no value. --accept-recommended records the recommended " +
			"option and the audit's value for every undecided gap that is not for the user, after " +
			"the --stdin lines; it is refused while a gap for the user is undecided. Nothing is " +
			"recorded when a line is refused. The decisions are committed with adopt finish, which " +
			"refuses while a gap is undecided.\n\n" +
			"On a live project the gaps are decided already, and --stdin with --by corrects the value " +
			"of a decided gap, such as one that names a tool the team does not use: each line keeps " +
			"the gap's option and gives the new value. The decision log names who corrected which gap; " +
			"the records are committed at the next commit point, request sync, on a branch other than the " +
			"base. A gap whose area is a process key also needs process set to change the committed " +
			"standard. A value that names the kit, a runner task id or a home path is recorded with a " +
			"warning, since it is copied into the committed records.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			if gapsFile != "" && (stdin || accept || by != "") {
				return errors.New("--import-gaps goes alone: import the gaps, read them, then decide them; --by goes with --stdin corrections on a live project")
			}
			if gapsFile == "" && !stdin && !accept {
				return errors.New("give --import-gaps FILE, --stdin or --accept-recommended")
			}
			name, err := nameOrFlag(args, flagName)
			if err != nil {
				return err
			}
			store, p, err := openProject(name)
			if err != nil {
				return err
			}
			if gapsFile != "" {
				return importGaps(cmd, store, p.Name, gapsFile)
			}
			rec, err := project.Load(store, p.Name)
			if err != nil {
				return err
			}
			if rec.Live() {
				if !stdin || accept {
					return fmt.Errorf("%w; %s", project.RefuseAdoptionDone(rec), project.CorrectGapsHint(p.Name))
				}
				text, err := promptText(cmd, nil, true)
				if err != nil {
					return err
				}
				decisions, err := project.ParseGapDecisions(text)
				if err != nil {
					return err
				}
				amended, err := project.AmendGaps(store, p.Name, decisions, by, time.Now())
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				if len(amended) == 0 {
					_, err = fmt.Fprintln(out, "nothing to correct: every value is recorded already")
					return err
				}
				for _, g := range amended {
					fmt.Fprintf(out, "corrected %s %s%s\n", g.ID, g.Choice, gapValue(g.Value))
					if project.GapProcessKey(g.Area) {
						fmt.Fprintf(out, "  %s is a process key: record it in the process standard too: hrk project process set %s --project %s\n",
							g.Area, project.ShellCommand([]string{g.Area + "=" + g.Value}), p.Name)
					}
				}
				_, err = fmt.Fprintf(out, "records: %s\n", project.RecordsCommitRoute(store, p.Name))
				return err
			}
			if by != "" {
				return errors.New("--by goes with corrections on a live project; before it goes live, decide with --stdin alone")
			}
			var decisions []project.GapDecision
			if stdin {
				text, err := promptText(cmd, nil, true)
				if err != nil {
					return err
				}
				if decisions, err = project.ParseGapDecisions(text); err != nil {
					return err
				}
			}
			d, err := project.DecideGaps(store, p.Name, decisions, accept, time.Now())
			if err != nil {
				return err
			}
			return printDecidedGaps(cmd.OutOrStdout(), p.Name, d)
		},
	}
	cmd.Flags().StringVar(&gapsFile, "import-gaps", "", "gaps.yaml written by the adopt-audit runner")
	cmd.Flags().BoolVar(&stdin, "stdin", false, "read decisions from stdin, one per line: A1 keep|move|skip \"<value>\"")
	cmd.Flags().BoolVar(&accept, "accept-recommended", false, "record the recommended option of every undecided gap that is not for the user")
	cmd.Flags().StringVar(&by, "by", "", "who corrects the gap values of a live project")
	cmd.Flags().StringVar(&flagName, "project", "", "project, the same as the name argument")
	return cmd
}

// maxGapsFile bounds the gaps file adopt decide reads.
const maxGapsFile = 256 << 10

// importGaps records the gaps of file in project name's record and lists
// them with the next step.
func importGaps(cmd *cobra.Command, s *state.Store, name, file string) error {
	f, err := os.Open(file)
	if err != nil {
		return fmt.Errorf("read the gaps file: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxGapsFile+1))
	if err != nil {
		return fmt.Errorf("read the gaps file: %w", err)
	}
	if len(data) > maxGapsFile {
		return fmt.Errorf("the gaps file is over %d KiB", maxGapsFile>>10)
	}
	var from project.AuditSource
	t, err := project.AuditTaskFor(s, name, file)
	if err != nil {
		return err
	}
	if t != nil {
		from = project.AuditSource{Task: t.ID, Report: t.FinishedAt}
	}
	done, err := project.ImportGaps(s, name, data, from, time.Now())
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "imported %d adoption gap(s) into %s", len(done.Gaps), name)
	if t != nil {
		fmt.Fprintf(out, " from the audit %s", t.ID)
	}
	if done.Kept > 0 {
		fmt.Fprintf(out, "; kept %d decision(s) of unchanged gaps", done.Kept)
	}
	fmt.Fprintln(out)
	for _, g := range done.Gaps {
		fmt.Fprintln(out, "  "+gapLine(g))
	}
	for _, w := range project.GapWarnings(done.Gaps) {
		fmt.Fprintln(out, "warning: "+w)
	}
	if done.CheckError != nil {
		fmt.Fprintf(out, "warning: %v; adopt finish compares no check\n", done.CheckError)
	} else if len(done.Checks) > 0 {
		fmt.Fprintf(out, "checks: %d of the repository's own, as the audit wrote them; adopt finish --run-checks runs each but the could-not-run ones in the main checkout with your environment, so read them first:\n", len(done.Checks))
		for _, c := range done.Checks {
			fmt.Fprintf(out, "  %s (audit: %s)\n", c.Command, c.Result)
		}
	}
	rec, err := project.Load(s, name)
	if err != nil {
		return err
	}
	next := project.GapsNext(rec)
	if next == "" {
		next = "hrk project status " + name
	}
	_, err = fmt.Fprintf(out, "next: %s\n", next)
	return err
}

// gapLine is one gap as adopt decide lists it.
func gapLine(g project.Gap) string {
	line := fmt.Sprintf("%s %s: %s, recommended %s%s", g.ID, g.Area, strings.Join(g.Options, "|"), g.Recommended, gapValue(g.Proposed))
	if g.Human {
		line += ", for the user"
	}
	if g.Choice != "" {
		line += ", decided " + g.Choice
	}
	return line
}

// gapValue is a gap's value as the output shows it after its option:
// quoted on one short line, "" when there is none.
func gapValue(v string) string {
	if v = oneLineText(v); v == "" {
		return ""
	}
	return fmt.Sprintf(" %q", truncate(v, 80))
}

func printDecidedGaps(out io.Writer, name string, d project.DecidedGaps) error {
	if len(d.Decided)+len(d.Accepted) == 0 {
		fmt.Fprintln(out, "nothing to decide: every gap is decided already")
	}
	for _, g := range d.Decided {
		fmt.Fprintf(out, "decided %s %s%s\n", g.ID, g.Choice, gapValue(g.Value))
	}
	for _, g := range d.Accepted {
		fmt.Fprintf(out, "accepted %s %s%s (recommended)\n", g.ID, g.Choice, gapValue(g.Value))
	}
	if len(d.Undecided) > 0 {
		ids := make([]string, 0, len(d.Undecided))
		for _, g := range d.Undecided {
			ids = append(ids, g.ID)
		}
		fmt.Fprintf(out, "undecided: %s\n", strings.Join(ids, ", "))
	}
	_, err := fmt.Fprintf(out, "next: hrk project status %s\n", name)
	return err
}

func newProjectAdoptFactsCommand() *cobra.Command {
	var asJSON bool
	var commits int
	cmd := &cobra.Command{
		Use:   "facts [name|path]",
		Short: "Print what a repository shows about how its team works, read from git alone",
		Long: "facts reads a registered project's repository, or the git repository holding a path " +
			"(default: the current folder), and prints: origin/HEAD and the default branch; the branches " +
			"grouped by prefix and the release/* branches; the tags and git describe of the default branch; " +
			"the share of the recent non-merge commits holding a ticket key (jira.key of the committed " +
			"process standard, else the prefix most commits hold); the merge style of the default branch; " +
			"the docs found at their usual paths; the CI files; the scripts of the root package.json; the " +
			"migration folders and their newest entry; whether plans/ and docs/ are git-ignored; and the " +
			"names of tracked files that look like secrets, never their contents. It spawns no runner and " +
			"writes no file, record or registry entry; the fetch updates only the remote-tracking refs, tags " +
			"and FETCH_HEAD. It reads the registry file alone and never " +
			"creates, locks or migrates the kit's state folder; a registry it cannot read only warns. " +
			"It first fetches the base branch's remote and prints the origin/<base> commit it describes; " +
			"a failed fetch only warns.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			arg := ""
			if len(args) == 1 {
				arg = args[0]
			}
			dir, name, warnings, err := factsTarget(arg)
			if err != nil {
				return err
			}
			f, err := project.ReadFacts(cmd.Context(), dir, commits)
			if err != nil {
				return err
			}
			f.Project, f.Warnings = name, append(warnings, f.Warnings...)
			if err := printFacts(cmd.OutOrStdout(), f, asJSON); err != nil || asJSON {
				return err
			}
			next := "hrk project status " + name
			if name == "" {
				next = fmt.Sprintf("register and audit it: hrk project adopt %s --team <%s>", project.ShellCommand([]string{dir}), strings.Join(project.Teams, "|"))
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "next: %s\n", next)
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the facts as JSON")
	cmd.Flags().IntVar(&commits, "commits", project.DefaultFactsCommits, "recent commits read for the ticket key share and the merge style")
	return cmd
}

// factsTarget returns the folder facts reads, the registered project's
// name ("" for an unregistered repository) and warnings. arg is a
// registered project's name, else a path; "" is the current folder. It
// reads the registry file alone, never through the store, so it creates,
// locks and migrates nothing; a registry it cannot read counts as no
// registration, with a warning.
func factsTarget(arg string) (dir, name string, warnings []string, err error) {
	var list []state.Project
	if stateFolder, err := stateDir(); err != nil {
		warnings = append(warnings, fmt.Sprintf("registry not read: %v", err))
	} else if list, err = state.ReadProjects(stateFolder); err != nil {
		warnings = append(warnings, fmt.Sprintf("registry not read, so no project is named: %v", err))
	}
	if arg != "" {
		if i := slices.IndexFunc(list, func(p state.Project) bool { return p.Name == arg }); i >= 0 {
			p := list[i]
			if p.Reserved {
				return "", "", warnings, fmt.Errorf("project %s is still being set up", p.Name)
			}
			return p.Path, p.Name, warnings, nil
		}
	}
	dir = arg
	if dir == "" {
		if dir, err = os.Getwd(); err != nil {
			return "", "", warnings, fmt.Errorf("find the current folder: %w", err)
		}
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return "", "", warnings, fmt.Errorf("%q is neither a registered project nor a folder", arg)
	}
	p, ok, err := state.ProjectIn(list, dir)
	if err != nil {
		return "", "", warnings, err
	}
	if ok {
		name = p.Name
	}
	return dir, name, warnings, nil
}

func printFacts(out io.Writer, f project.Facts, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(f)
	}
	_, err := io.WriteString(out, f.Text())
	return err
}

// fetchHelp says how the adoption steps bring the base up to date.
const fetchHelp = "Every adopt step that reads or decides from the repository first fetches the remote " +
	"of the base branch (branch.<base>.remote, else origin, else the only remote): its branches, then " +
	"its tags in a separate step that never moves a local tag, with a timeout, no prompt and " +
	"--no-prune; never a pull, merge, checkout or rebase, and the working tree " +
	"and current branch stay as they are. The base is origin/<base>. When the fetch fails, the steps " +
	"that only read warn and go on; apply, finish and project run adopt-docs and adopt-baseline refuse " +
	"unless --allow-stale-refs is given. A local base branch behind its upstream is reported with the " +
	"command that fast-forwards it; the kit never moves it. A repository with no remote works on its " +
	"local branches, with a note; several remotes without origin or branch.<base>.remote make it " +
	"ambiguous, which the steps that write refuse unless --allow-stale-refs is given."

func newProjectAdoptApplyCommand() *cobra.Command {
	var flagName string
	var dryRun, allowStale bool
	cmd := &cobra.Command{
		Use:   "apply [name] [--dry-run]",
		Short: "Record the decided adoption gaps in the process standard, then adopt the handbook layout",
		Long: "apply records, with process set, the value of each decided gap (keep or move) whose area " +
			"is a process key and whose value the committed process standard does not hold yet, then " +
			"runs handbook apply: the missing handbook files and sections, never overwriting, moving or " +
			"renaming a file. Each commits its files alone in the main checkout. A gap decided skip, one " +
			"whose decision records no value and one whose area is not a process key record nothing; the " +
			"adopt-baseline runner lists them in " + project.AdoptionPath + ". It refuses on a live or " +
			"graduated project; before the audit's gaps are imported; while the newest audit's gaps are " +
			"not imported, a gap is undecided, two gaps record different values for one key or an audit " +
			"runs; without a team size; after a failed fetch of the base's remote, unless --allow-stale-refs; " +
			"and while the main checkout is busy, on a detached HEAD or on a shared branch (main, master, " +
			"develop, development, release/* and those branch.protection, branch.model and " +
			"release.branch-pattern name), printing the command that creates a branch from origin/<base> " +
			"named as branch.pattern says. A gap decided move, or keep with a value that starts with " +
			"target:, is recorded as not in place yet, with a backlog item. It warns about review.paths " +
			"globs and files.* paths that match no file at HEAD. A decided value replaces a different committed one, such as one set " +
			"with process set after the decision; the output prints it as key: old -> new. Running it again " +
			"records nothing new. --dry-run prints the values and the handbook steps, says why apply would " +
			"refuse in the checkout as it is, busy included, and changes nothing but what the fetch updates.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			name, err := nameOrFlag(args, flagName)
			if err != nil {
				return err
			}
			store, p, err := openProject(name)
			if err != nil {
				return err
			}
			a, err := project.ApplyAdoption(cmd.Context(), store, p.Name, dryRun, allowStale)
			printAdoptApplied(cmd.OutOrStdout(), p.Name, a, dryRun, err == nil)
			return err
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print what would change and change nothing")
	cmd.Flags().BoolVar(&allowStale, "allow-stale-refs", false, "apply even though the fetch of the base branch's remote failed, on the refs as they are")
	cmd.Flags().StringVar(&flagName, "project", "", "project, the same as the name argument")
	return cmd
}

// printAdoptApplied prints what adopt apply recorded, or would record on
// a dry run, and the next step once it succeeded. After a failure it
// prints only what was committed before it.
func printAdoptApplied(out io.Writer, name string, a project.AdoptApplied, dryRun, ok bool) {
	verb := "recorded"
	if dryRun {
		verb = "would record"
	}
	if ok || a.ProcessCommit != "" {
		for _, k := range a.Keys() {
			if was, ok := a.Replaced[k]; ok {
				fmt.Fprintf(out, "%s %s: %s -> %s\n", verb, k, was, a.Values[k])
				continue
			}
			fmt.Fprintf(out, "%s %s=%s\n", verb, k, a.Values[k])
		}
	}
	if a.ProcessCommit != "" {
		fmt.Fprintf(out, "committed %d value(s) in %s: %s\n", len(a.Values), project.ProcessPath, shortCommit(a.ProcessCommit))
	}
	if a.Fresh.Ref != "" {
		fmt.Fprintf(out, "base: %s\n", a.Fresh.Line())
	}
	if a.Moved != "" {
		fmt.Fprintf(out, "note: %s\n", a.Moved)
	}
	for _, m := range a.Mismatches {
		fmt.Fprintf(out, "warning: %s; correct it with hrk project process set --project %s, adopt finish refuses it\n", m, name)
	}
	if ok {
		for _, g := range a.Other {
			if project.IsLayoutDoc(g.Area) && g.Choice == project.GapKeep && g.Value != "" {
				if slices.ContainsFunc(a.Handbook.Steps, func(st project.HandbookStep) bool {
					return st.Doc.Path == g.Area && st.Action == project.HandbookKeep && st.Path != g.Area
				}) {
					fmt.Fprintf(out, "note: %s keeps %s in place of %s; the handbook gets no duplicate of it\n", g.ID, g.Value, g.Area)
				} else {
					fmt.Fprintf(out, "note: %s names %s in place of %s, but that is no file of the repository, so the handbook keeps or adds %s\n", g.ID, g.Value, g.Area, g.Area)
				}
				continue
			}
			fmt.Fprintf(out, "note: %s %s is not a process key; the baseline lists it\n", g.ID, g.Area)
		}
		for _, id := range a.Superseded {
			state := "superseded"
			if dryRun {
				state = "would be superseded"
			}
			fmt.Fprintf(out, "backlog %s: %s, as its gap is no longer decided so\n", id, state)
		}
		for _, b := range a.Backlog {
			if b.ID == "" {
				fmt.Fprintf(out, "would add to the backlog: %s\n", b.Text)
				continue
			}
			fmt.Fprintf(out, "backlog %s: %s\n", b.ID, b.Text)
		}
	}
	if ok || a.Handbook.Commit != "" {
		for _, st := range a.Handbook.Steps {
			if st.Action != project.HandbookKeep {
				fmt.Fprintln(out, st.Line())
			}
		}
	}
	if a.Handbook.Commit != "" {
		fmt.Fprintf(out, "changed %d handbook file(s); committed in %s\n", a.Handbook.Changes(), shortCommit(a.Handbook.Commit))
	}
	if !ok {
		return
	}
	if dryRun {
		fmt.Fprintf(out, "dry run: would record %d value(s) and change %d handbook file(s); nothing was changed\n", len(a.Values), a.Handbook.Changes())
		if a.Refusal != "" {
			fmt.Fprintf(out, "note: apply would refuse now: %s\n", a.Refusal)
		}
		return
	}
	if len(a.Values) == 0 && a.Handbook.Commit == "" {
		fmt.Fprintln(out, "nothing to apply: the process standard holds the decided values and the handbook follows the layout")
	}
	if a.Handbook.Check.Project != "" {
		printProcess(out, a.Handbook.Check)
	}
	fmt.Fprintf(out, "next: write the reverse docs, then the baseline, on this branch: hrk project run %s --project %s, then hrk project run %s --project %s\n",
		project.AdoptDocsStage, name, project.AdoptBaselineStage, name)
}

func newProjectAdoptStaleCommand() *cobra.Command {
	var flagName string
	cmd := &cobra.Command{
		Use:   "stale [name]",
		Short: "Name the sections of the as-built description whose evidence changed since it was checked",
		Long: "stale reads " + project.AsBuiltPath + " committed at HEAD: in each \"## \" section the " +
			"paths in backticks after \"Evidence:\", and its front matter built-on, the merge base with the " +
			"base branch it was written on. The description describes the tree of the commit that last " +
			"changed it, so a section is stale when one of its evidence files differs between that commit " +
			"and HEAD; stale names the commits since that touched each changed file. A description merged " +
			"together with its change therefore stays current, squash merges included. A cited file the " +
			"repository holds neither there nor at HEAD is listed as missing evidence, which makes no " +
			"section stale. built-on that is no commit of HEAD's history only adds a warning. It changes " +
			"nothing, prints nothing to update when HEAD holds no description, and exits non-zero while a " +
			"section is stale. Evidence may be a glob; a document several sections cite, such as README.md, " +
			"stales only the sections with no narrower evidence. It first fetches the base branch's remote; " +
			"a failed fetch only warns. Update the description in the same pull request as a change that " +
			"alters it, and commit it last; for changes merged already, take a request to refresh it.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, err := nameOrFlag(args, flagName)
			if err != nil {
				return err
			}
			_, p, err := openProject(name)
			if err != nil {
				return err
			}
			values, _ := project.CommittedProcess(cmd.Context(), p.Path)
			fresh := project.Refresh(cmd.Context(), p.Path, values)
			for _, w := range fresh.Warnings(p.Path, time.Now()) {
				fmt.Fprintln(cmd.ErrOrStderr(), w)
			}
			st, err := project.CheckAsBuilt(cmd.Context(), p.Path)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if fresh.Ref != "" {
				fmt.Fprintf(out, "base: %s\n", fresh.Line())
			}
			if !st.Found {
				_, err := fmt.Fprintf(out, "%s holds no %s at HEAD; nothing to check\n", p.Name, project.AsBuiltPath)
				return err
			}
			fmt.Fprintf(out, "%s of %s: built on %s, last changed in %s, %d evidence file(s); %d stale, %d current, %d without evidence\n",
				project.AsBuiltPath, p.Name, shortCommit(st.BuiltOn), shortCommit(st.Since), st.Files, len(st.Stale), len(st.Current), len(st.Unchecked))
			if st.Warning != "" {
				fmt.Fprintf(out, "warning: %s\n", st.Warning)
			}
			for _, line := range st.Lines() {
				fmt.Fprintf(out, "stale %s\n", line)
			}
			for _, line := range st.SharedLines() {
				fmt.Fprintf(out, "note: shared evidence %s\n", line)
			}
			for _, line := range st.MissingLines() {
				fmt.Fprintf(out, "missing evidence %s\n", line)
			}
			for _, line := range st.UnreadLines() {
				fmt.Fprintf(out, "unread evidence %s\n", line)
			}
			if len(st.Unchecked) > 0 {
				fmt.Fprintf(out, "without evidence: %s\n", strings.Join(st.Unchecked, ", "))
			}
			if len(st.Cut) > 0 {
				fmt.Fprintf(out, "unchecked: more than %d evidence files cited; sections not fully checked: %s\n", project.MaxEvidenceFiles, strings.Join(st.Cut, ", "))
			}
			if len(st.Stale) == 0 {
				return nil
			}
			if st.Merged {
				fmt.Fprintf(out, "next: the changes came from pull requests merged already, so take a request to refresh the description, with the stale sections above as its brief: hrk project request <KEY> --project %s --stdin\n", p.Name)
			} else {
				fmt.Fprintf(out, "next: update the stale sections and their evidence in the pull request that changed them, set built-on to the merge base with the base branch and commit the description last\n")
			}
			return fmt.Errorf("%d section(s) of %s are stale", len(st.Stale), project.AsBuiltPath)
		},
	}
	cmd.Flags().StringVar(&flagName, "project", "", "project, the same as the name argument")
	return cmd
}

func newProjectAdoptFinishCommand() *cobra.Command {
	var flagName string
	var o project.AdoptFinishOptions
	cmd := &cobra.Command{
		Use:   "finish [name]",
		Short: "Turn a registered project into a live project",
		Long: "finish fetches the base branch's remote, then records that the project is live, with " +
			"the merge base of HEAD and origin/<base> as the adoption commit, which survives a squash " +
			"merge, and the time, then commits the kit's rendered records (handbook/product/project.md and " +
			"the files beside it) alone. Live projects have no milestones, so roadmap.md is skipped. " +
			"Existing record files without a generated header (\"Generated from the project record\" or the one releases before 0.22.0 wrote) are left unchanged, with a warning. " +
			"It refuses while HEAD holds no adoption baseline (" +
			project.AdoptionPath + ", which the adopt-baseline runner writes); while the process standard misses a required " +
			"item, counting the files a new project's scaffold milestone would write as missing; " +
			"while the latest adopt-audit runner is done but its gaps are not imported, or an " +
			"imported gap is undecided (see adopt decide); " +
			"while a milestone is in progress or a runner of a discovery stage, a change request or " +
			"graduation or an adoption audit has not ended; while the project's folder is gone or is not a git " +
			"repository; and while the main checkout is busy, on a detached HEAD, or on the base " +
			"branch (branch.base in the process standard, else origin's HEAD, else a local main or " +
			"master), which takes merged work only. It also refuses while it cannot tell the base " +
			"branch; after a failed fetch, unless --allow-stale-refs; while adopted-at or built-on is not " +
			"the merge base with origin/<base>; while a review.paths glob or files.* path matches no file " +
			"at HEAD. The audit's quick checks (checks: in gaps.yaml), kept at import, run only with " +
			"--run-checks, at HEAD and, when one fails, at the merge base; finish refuses one that passes " +
			"at the base and fails at HEAD, or that it could not compare, and --skip-checks goes live " +
			"without them. --update-bases moves adopted-at and built-on to the merge base after a sync " +
			"merge when the files they cite did not change. A live project has no gate outcome or milestone, so run finish again to commit " +
			"its later record changes (decisions, backlog, team, dependencies, change requests, " +
			"handbook adoption), or the records a failed commit left out.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			name, err := nameOrFlag(args, flagName)
			if err != nil {
				return err
			}
			store, p, err := openProject(name)
			if err != nil {
				return err
			}
			d, err := project.AdoptFinish(cmd.Context(), store, p.Name, time.Now(), o)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if d.Fresh.Ref != "" {
				fmt.Fprintf(out, "base: %s\n", d.Fresh.Line())
			}
			for _, b := range d.Bases {
				fmt.Fprintf(out, "moved %s\n", b)
			}
			if d.BasesCommit != "" {
				fmt.Fprintf(out, "committed the move in %s\n", shortCommit(d.BasesCommit))
			}
			for _, c := range d.Checks {
				fmt.Fprintln(out, checkRunLine(c))
			}
			switch {
			case d.Updated:
				fmt.Fprintf(out, "%s is live, adopted at %s; committed %d pending record change(s)\n", p.Name, shortCommit(d.Commit), d.Pending)
			case d.Retried:
				fmt.Fprintf(out, "%s was live already, adopted at %s; committed the records an earlier finish left out\n", p.Name, shortCommit(d.Commit))
			default:
				fmt.Fprintf(out, "%s is live, adopted at %s\n", p.Name, shortCommit(d.Commit))
			}
			if len(d.Planned) > 0 {
				fmt.Fprintf(out, "note: planned milestones %s stay in the record and are not run; a live project runs no milestone\n", strings.Join(d.Planned, ", "))
			}
			if d.Snapshot != "" {
				fmt.Fprintf(out, "records: committed in %s\n", shortCommit(d.Snapshot))
			}
			if rec, lerr := project.Load(store, p.Name); lerr == nil {
				if step := project.AdoptionUnmerged(cmd.Context(), p.Path, rec); step != "" {
					_, err = fmt.Fprintf(out, "next: %s; then hrk project status %s\n", step, p.Name)
					return err
				}
			}
			_, err = fmt.Fprintf(out, "next: hrk project status %s\n", p.Name)
			return err
		},
	}
	cmd.Flags().StringVar(&flagName, "project", "", "project, the same as the name argument")
	cmd.Flags().BoolVar(&o.AllowStale, "allow-stale-refs", false, "finish even though the fetch of the base branch's remote failed, on the refs as they are")
	cmd.Flags().BoolVar(&o.RunChecks, "run-checks", false, "run the repository's own checks the audit listed, in the main checkout, and refuse one the adoption broke")
	cmd.Flags().BoolVar(&o.SkipChecks, "skip-checks", false, "go live without running or comparing the repository's own checks the audit listed")
	cmd.Flags().BoolVar(&o.UpdateBases, "update-bases", false, "move adopted-at and built-on to the merge base when they name an older commit of the base and the files they cite did not change, as after a sync merge, and commit that")
	return cmd
}

// nameOrFlag is the project named by the optional name argument or by
// --project, which may both be given only when they agree.
func nameOrFlag(args []string, flag string) (string, error) {
	if len(args) == 0 {
		return flag, nil
	}
	if flag != "" && flag != args[0] {
		return "", fmt.Errorf("the name %s and --project %s differ; give one of them", args[0], flag)
	}
	return args[0], nil
}

// checkRunLine says how one of the repository's own checks fared when
// finish compared it between the base and HEAD, claiming no more than the
// runs showed.
func checkRunLine(c project.CheckRun) string {
	switch {
	case c.Head:
		return fmt.Sprintf("check %s: passes at HEAD", c.Command)
	case c.New():
		return fmt.Sprintf("check %s: fails at HEAD, passes at the base", c.Command)
	case c.Uncompared != "":
		return fmt.Sprintf("check %s: fails at HEAD; not compared with the base: %s", c.Command, c.Uncompared)
	case c.BaseRan:
		return fmt.Sprintf("check %s: fails at HEAD and at the base, in a worktree of the base without ignored files", c.Command)
	}
	return fmt.Sprintf("check %s: fails at HEAD", c.Command)
}
