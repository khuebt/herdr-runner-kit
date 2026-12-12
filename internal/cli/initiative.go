package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

func newProjectInitiativeCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "initiative",
		Short: "Write and decide the delta pack of large work on a live project",
		Long: "An initiative is large work on a live project: a request the user made ready on an " +
			"initiative route (initiative:<slug>). Its delta pack, written by a runner under " +
			project.InitiativesDir + "/<slug>/pack-v<n>/ (or, when the process standard records " +
			project.InitiativesKey + ", one file <slug>-pack-v<n>.md in that folder), says what changes against the live release, " +
			"in which migration order, how it rolls out and back, and in which phases. The user owns its " +
			"gate: approve, changes and reject record their outcome, bound to the content of the pack " +
			"folder or file, so a changed pack reopens the gate, and so does a later request of class scope " +
			"for the initiative. Once approved, run starts its phases, each a request on its own " +
			"branch, and close records it done once every phase is merged; release notes then " +
			"publish its merged requests.",
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newInitiativePackCommand(),
		newInitiativeGateCommand("approve"), newInitiativeGateCommand("changes"), newInitiativeGateCommand("reject"),
		newInitiativeRunCommand(), newInitiativeCloseCommand(),
		newInitiativeListCommand(), newInitiativeStatusCommand())
	return cmd
}

func newInitiativePackCommand() *cobra.Command {
	var o project.InitiativePackOptions
	var run stageRun
	var stdin bool
	cmd := &cobra.Command{
		Use:   "pack <KEY> [--slug S]",
		Short: "Start the runner that writes the delta pack of a request's initiative",
		Long: "pack starts the delta-pack runner for request KEY, which the user made ready on an " +
			"initiative route. It records the initiative when it is new, then the runner writes the next " +
			"version under " + project.InitiativesDir + "/<slug>/pack-v<n>/ (or as <slug>-pack-v<n>.md in the " +
			"folder " + project.InitiativesKey + " records) and commits it on the " +
			"current branch of the main checkout, which must not be the base branch. The pack is " +
			"markdown with front matter (initiative, epic, version, built-on) and a yaml block of phases. " +
			"--slug defaults to the slug of the request's route.",
		Example: `  hrk project initiative pack GCD-19
  echo "Phase the rollout by tenant" | hrk project initiative pack GCD-19 --slug ai-agent --stdin`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			var err error
			if stdin {
				if run.Notes, err = promptText(cmd, nil, true); err != nil {
					return err
				}
			}
			o.Key = args[0]
			if run.Cwd, err = os.Getwd(); err != nil {
				return fmt.Errorf("find the current folder: %w", err)
			}
			r, err := openRunner()
			if err != nil {
				return err
			}
			dirs, err := claudeConfigs(nil)
			if err != nil {
				return err
			}
			run.Tools, _ = newToolProbe(dirs).detect(cmd.Context())
			run.Warn = func(line string) { fmt.Fprintln(cmd.ErrOrStderr(), line) }
			return packInitiative(cmd.Context(), cmd.OutOrStdout(), r, run, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&run.Project, "project", "", "project of the request (default: the project holding the current folder, else the only one)")
	f.StringVar(&o.Slug, "slug", "", "slug of the initiative (default: the one the request's route names)")
	f.BoolVar(&stdin, "stdin", false, "read notes for the runner from stdin; they reach it as untrusted data")
	f.StringSliceVar(&run.After, "after", nil, "start only when these tasks are done")
	f.StringVar(&run.Agent, "agent", "", "agent spec harness[:model[:effort]], overriding the report kind's default")
	f.StringVar(&run.ClaudeConfig, "claude-config", "", "Claude config folder of a Claude runner, as a path or a name such as claude2")
	f.StringVar(&run.Language, "language", "", "language of the runner's report summaries and questions")
	return cmd
}

// packInitiative records the initiative of a request when it is new and
// starts its delta-pack runner. A runner that fails to start takes a new
// initiative back.
func packInitiative(ctx context.Context, out io.Writer, r *runner.Runner, o stageRun, req project.InitiativePackOptions) error {
	stage, err := project.LoadStage(project.DeltaPackStage)
	if err != nil {
		return err
	}
	p, err := resolveProject(r.Store, o.Project, o.Cwd)
	if err != nil {
		return err
	}
	if p.Reserved {
		return fmt.Errorf("project %s is still being set up", p.Name)
	}
	h, err := stageHarness(r, stage, o.Agent)
	if err != nil {
		return err
	}
	req.Now = time.Now()
	opened, err := project.OpenInitiative(ctx, r.Store, p, req)
	if err != nil {
		return err
	}
	t, err := spawnDeltaPack(ctx, r, o, p, stage, h, opened)
	if err != nil {
		if derr := project.DropInitiative(r.Store, p.Name, opened); derr != nil {
			return fmt.Errorf("%w; initiative %s stays recorded without a runner: %v", err, opened.Initiative.Slug, derr)
		}
		return err
	}
	slug := opened.Initiative.Slug
	if opened.New {
		fmt.Fprintf(out, "initiative %s recorded for request %s of %s\n", slug, opened.Request.Key, p.Name)
	}
	fmt.Fprintln(out, spawnLine(t))
	layout, err := project.CommittedLayout(ctx, p.Path, slug)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "it writes %s and commits it on %s, the main checkout's branch; then ask the user to read it and decide: hrk project initiative approve|changes|reject %s --by <name>\n",
		layout.Where(opened.Version), cmp.Or(project.HeadBranch(ctx, p.Path), "the current branch"), slug)
	fmt.Fprintf(out, "note: merge that branch into the base before initiative run, which cuts every phase from the base, so a branch holding the pack alone merges fastest; for the next pack, switch the main checkout to one before you run pack, such as: %s\n",
		project.BranchCommand(ctx, p.Path, opened.Request.Key, slug+"-pack"))
	parallelNote(r.Store, p.Name, o.Warn)
	if err := project.SetInitiativeTask(r.Store, p.Name, slug, t.ID); err != nil {
		return fmt.Errorf("%s started for initiative %s, but the record does not name it: %w", t.ID, slug, err)
	}
	return nil
}

// spawnDeltaPack starts the delta-pack runner of an initiative, which
// carries its epic's ticket.
func spawnDeltaPack(ctx context.Context, r *runner.Runner, o stageRun, p state.Project, stage project.Stage, h task.Harness, opened project.InitiativeOpened) (*task.Task, error) {
	rec, err := project.Load(r.Store, p.Name)
	if err != nil {
		return nil, err
	}
	if err := project.CheckRequires(ctx, p.Path, rec, stage); err != nil {
		return nil, err
	}
	data := project.NewStageData(rec, p.Path, o.Tools, o.Notes, time.Now())
	if err := project.DeltaPackStageData(ctx, r.Store, &data, p.Path, opened); err != nil {
		return nil, err
	}
	o.Ticket = opened.Request.Key
	title := fmt.Sprintf("%s %s: delta pack %s v%d", p.Name, opened.Request.Key, opened.Initiative.Slug, opened.Version)
	return spawnStage(ctx, r, o, p, stage, h, data, title)
}

var initiativeVerbs = map[string]struct{ short, long string }{
	"approve": {
		short: "Record the user's approval of an initiative's delta pack",
		long: "approve records the user's approval of the highest pack version of the initiative " +
			"committed at HEAD, bound to the content of its folder, and commits the records on the " +
			"current branch. It refuses a pack with changes not committed, a version already decided " +
			"for the same content, and a pack whose front matter or phases do not check: unique phase " +
			"ids, tickets and branches, ticket keys of the project other than the epic, dependencies " +
			"on known phases, each once and without a cycle, branch names git accepts other than the " +
			"base branch, and paths that are clean globs relative to the repository root. An approval clears a scope change that reopened the " +
			"gate. Only the user decides it: run it when they said so, naming them with --by.",
	},
	"changes": {
		short: "Record that the user wants changes to an initiative's delta pack",
		long: "changes records that the user wants changes to the highest committed pack version of " +
			"the initiative, commits the records on the current branch, and sends the feedback read " +
			"from stdin to its open delta-pack runner, which writes the next version.",
	},
	"reject": {
		short: "Record that the user rejected an initiative's delta pack",
		long: "reject records that the user rejected the highest committed pack version of the " +
			"initiative, with the reason in --note, and commits the records on the current branch.",
	},
}

func newInitiativeGateCommand(verb string) *cobra.Command {
	v := initiativeVerbs[verb]
	o := project.InitiativeDecideOptions{Outcome: verb}
	var name string
	var stdin bool
	cmd := &cobra.Command{
		Use:   verb + " <slug> --by NAME",
		Short: v.short, Long: v.long,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			o.Slug = args[0]
			feedback := ""
			if verb == "changes" {
				if !stdin {
					return errors.New("give the feedback on stdin with --stdin")
				}
				var err error
				if feedback, err = promptText(cmd, nil, true); err != nil {
					return err
				}
				if feedback == "" {
					return errors.New("the feedback on stdin is empty")
				}
			}
			r, err := openRunner()
			if err != nil {
				return err
			}
			cwd, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("find the current folder: %w", err)
			}
			p, err := resolveProject(r.Store, name, cwd)
			if err != nil {
				return err
			}
			return decideInitiative(cmd, r, p, o, feedback)
		},
	}
	f := cmd.Flags()
	f.StringVar(&name, "project", "", "project of the initiative (default: the project holding the current folder, else the only one)")
	f.StringVar(&o.By, "by", "", "who decided: the user, by name (required)")
	switch verb {
	case "changes":
		f.BoolVar(&stdin, "stdin", false, "read the feedback from stdin")
	default:
		f.StringVar(&o.Note, "note", "", "a short note kept with the outcome; required with reject")
	}
	return cmd
}

// decideInitiative records an initiative gate outcome, then closes or
// reaches its delta-pack runner: an approval or a rejection lets its kept
// tab close, and changes go to it as a revision request.
func decideInitiative(cmd *cobra.Command, r *runner.Runner, p state.Project, o project.InitiativeDecideOptions, feedback string) error {
	ctx, out := cmd.Context(), cmd.OutOrStdout()
	d, err := project.DecideInitiative(ctx, r.Store, p.Name, o)
	if d.Version == "" {
		return err
	}
	fmt.Fprintf(out, "initiative %s pack %s %s by %s", d.Slug, d.Version, strings.ReplaceAll(d.Status, "-", " "), oneLineText(o.By))
	if d.Commit != "" {
		fmt.Fprintf(out, "; records committed in %s", shortCommit(d.Commit))
	}
	fmt.Fprintln(out)
	if err != nil {
		return err
	}
	if d.Replaced != "" {
		fmt.Fprintf(out, "note: %s changed since it was %s under the same version; this outcome replaces that one\n",
			d.Folder, strings.ReplaceAll(d.Replaced, "-", " "))
	}
	if d.Reapproved {
		fmt.Fprintln(out, "the scope change that reopened the gate is approved with it")
	}
	if d.Status == project.GateApproved {
		fmt.Fprintf(out, "phases: %d in %s\n", d.Phases, d.File)
	}
	rec, err := project.Load(r.Store, p.Name)
	if err != nil {
		return err
	}
	var latest *task.Task
	for _, in := range rec.Initiatives {
		if in.Slug != d.Slug {
			continue
		}
		for _, id := range in.Tasks {
			t, err := r.Store.Get(id)
			if err != nil {
				continue
			}
			latest = t
			if d.Status != project.GateChangesRequested && t.Keep {
				if _, err := r.Keep(ctx, t.ID, false); err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "note: %s keeps its tab open: %v\n", t.ID, err)
				}
			}
		}
	}
	if d.Status == project.GateChangesRequested {
		sendInitiativeFeedback(cmd, r, p, latest, d, feedback)
	}
	return nil
}

// sendInitiativeFeedback asks the initiative's open delta-pack runner to
// write the next version, else prints the command that starts one.
func sendInitiativeFeedback(cmd *cobra.Command, r *runner.Runner, p state.Project, t *task.Task, d project.InitiativeDecided, feedback string) {
	out := cmd.OutOrStdout()
	// The decision just read the layout, so it reads here again.
	layout, err := project.CommittedLayout(cmd.Context(), p.Path, d.Slug)
	if err != nil {
		layout = project.PackLayout{Slug: d.Slug}
	}
	next := layout.Where(versionOf(d.Version) + 1)
	if t != nil && t.Herdr.PaneID != "" && !t.Herdr.Closed && t.Status != task.Stopped {
		msg := fmt.Sprintf("The user requested changes to initiative %s pack %s. Feedback:\n\n%s\n\nWrite the revision as %s, commit it on the current branch and report again; leave committed packs unchanged.",
			d.Slug, d.Version, feedback, next)
		working, err := r.Send(cmd.Context(), t.ID, msg)
		if err == nil {
			how := "it is revising"
			if !working {
				how = "no turn start was seen yet, so it may not have taken it"
			}
			fmt.Fprintf(out, "feedback: sent to %s; %s\n", t.ID, how)
			return
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "note: could not send the feedback to %s: %v\n", t.ID, err)
	}
	fmt.Fprintf(out, "feedback: no open delta-pack runner; start a revision with the same feedback on stdin: hrk project initiative pack %s --project %s --stdin\n",
		d.Epic, p.Name)
}

func newInitiativeListCommand() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the initiatives of a live project with their gates",
		Long: "list prints every initiative of the project's record: its slug, epic, gate status as the " +
			"committed packs show it, the highest committed pack, the recorded outcome, its latest " +
			"delta-pack runner and its title.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, p, err := openProject(name)
			if err != nil {
				return err
			}
			rec, err := project.Load(store, p.Name)
			if err != nil {
				return err
			}
			return printInitiatives(cmd.OutOrStdout(), rec, project.InitiativeGates(cmd.Context(), p.Path, rec))
		},
	}
	cmd.Flags().StringVar(&name, "project", "", "project to list (default: the project holding the current folder, else the only one)")
	return cmd
}

// printInitiatives writes the initiatives of rec as a table.
func printInitiatives(out io.Writer, rec project.Record, gates []project.InitiativeGate) error {
	if len(gates) == 0 {
		hint := "write the delta pack of a large request with: hrk project initiative pack <KEY> --project " + rec.Name
		if !rec.Live() {
			hint = "initiatives are for live projects"
		}
		_, err := fmt.Fprintf(out, "%s has no initiatives; %s\n", rec.Name, hint)
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "SLUG\tEPIC\tGATE\tPACK\tOUTCOME\tTASK\tTITLE")
	for _, g := range gates {
		in, pack := g.Initiative, "-"
		if g.Gate.Committed > 0 {
			pack = project.Version(g.Gate.Committed)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", in.Slug, in.Epic, g.Status(), pack, outcomeText(in.Gate),
			orDash(in.LastTask()), orDash(oneLineText(in.Title)))
	}
	return w.Flush()
}

// outcomeText is the last outcome recorded for a gate, or "-".
func outcomeText(g project.Gate) string {
	if g.Status == "" {
		return "-"
	}
	return g.Status + " " + g.Version
}

func newInitiativeStatusCommand() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "status <slug>",
		Short: "Show one initiative: its gate, its latest pack and its phases",
		Long: "status prints the initiative's epic, its gate as the committed packs show it, the " +
			"recorded outcome, a scope change waiting for a new approval, its latest delta-pack runner, " +
			"and the phases of its highest committed pack, or why they do not check; once a pack is " +
			"approved, the phases of the approved one, each with its latest runner, its request's status " +
			"and the failed or stopped phase that blocks it.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, p, err := openProject(name)
			if err != nil {
				return err
			}
			rec, err := project.Load(store, p.Name)
			if err != nil {
				return err
			}
			st, err := project.ReadInitiativeStatus(cmd.Context(), p.Path, rec, args[0])
			if err != nil {
				return err
			}
			tasks, err := store.List()
			if err != nil {
				return err
			}
			st.SetRunners(rec, tasks)
			_, err = io.WriteString(cmd.OutOrStdout(), st.Text(rec.Name))
			return err
		},
	}
	cmd.Flags().StringVar(&name, "project", "", "project of the initiative (default: the project holding the current folder, else the only one)")
	return cmd
}

func newInitiativeRunCommand() *cobra.Command {
	var o stageRun
	var dryRun bool
	var by string
	var agents []string
	cmd := &cobra.Command{
		Use:   "run <slug> [--dry-run]",
		Short: "Start the runners of an approved initiative's phases",
		Long: "run reads the phases of the pack version the user approved, committed at HEAD, and " +
			"starts one code runner per phase: carrying the phase's ticket, in a worktree on the " +
			"phase's branch cut from the base branch (branch.base, else origin's HEAD), after the " +
			"runners of the phases it depends on (--after). An independent review runner follows a " +
			"phase that has a migration or whose paths meet review.paths. Each phase's ticket gets a " +
			"request, made or linked, recorded in-progress on the initiative's route; its runner first " +
			"commits <KEY>.md in the request folder (files.requests, default " + project.RequestsDir +
			"), keeping an existing default card at its path (the draft comes from its request runner, else " +
			"one the kit writes from the pack), and the request moves to in-review on done and to " +
			"merged when cleanup finds its branch merged. Phases run alongside other requests. Run it " +
			"again after a phase failed or was stopped: done and running phases are kept, failed and " +
			"stopped ones run again on <branch>-r<k>, and the phases waiting on them wait on the new " +
			"runners. It is refused on a project that is not live, while the gate is not approved or " +
			"was reopened, on a closed initiative, and inside a runner; nothing is committed. --dry-run " +
			"prints the waves of phases and the card paths new runners will commit, and starts nothing.",
		Example: `  hrk project initiative run ai-agent --dry-run
  hrk project initiative run ai-agent`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			var err error
			if o.Cwd, err = os.Getwd(); err != nil {
				return fmt.Errorf("find the current folder: %w", err)
			}
			r, err := openRunner()
			if err != nil {
				return err
			}
			o.Warn = func(line string) { fmt.Fprintln(cmd.ErrOrStderr(), line) }
			return runInitiative(cmd.Context(), cmd.OutOrStdout(), r, o, agents, args[0], by, dryRun)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Project, "project", "", "project of the initiative (default: the project holding the current folder, else the only one)")
	f.BoolVar(&dryRun, "dry-run", false, "print the waves of phases and what run would start, and start nothing")
	f.StringVar(&by, "by", "", "who started it, kept with the decisions (default: git's author name in the project)")
	f.StringArrayVar(&agents, "agent", nil, "agent spec harness[:model[:effort]] for every phase the run starts, overriding the code kind's default; "+
		"ID=SPEC (repeatable) sets one phase and wins over the pack's agent and the plain spec")
	f.StringVar(&o.ClaudeConfig, "claude-config", "", "Claude config folder of a Claude runner, as a path or a name such as claude2")
	f.StringVar(&o.Language, "language", "", "language of the runners' report summaries and questions")
	return cmd
}

// phaseAgents resolves the agent of each phase of the pack from the --agent
// values: the plain spec every phase takes, and the ID=SPEC of single
// phases. The agent of a phase is the one named for it, else its own in the
// pack, else the plain spec; "" means the code kind's default. It returns
// the plain spec and the agent of every phase that has one.
func phaseAgents(phases []project.Phase, flags []string) (plain string, byPhase map[string]string, err error) {
	ids := make([]string, len(phases))
	for i, ph := range phases {
		ids[i] = ph.ID
	}
	named := map[string]string{}
	for _, v := range flags {
		id, spec, found := strings.Cut(v, "=")
		if !found {
			if plain != "" {
				return "", nil, fmt.Errorf("--agent %q: only one plain spec is allowed; name a phase with ID=SPEC, one of %s", v, strings.Join(ids, ", "))
			}
			plain = v
			continue
		}
		if !slices.Contains(ids, id) {
			return "", nil, fmt.Errorf("--agent %q: no phase %q in the pack; the phases are %s", v, id, strings.Join(ids, ", "))
		}
		if _, dup := named[id]; dup {
			return "", nil, fmt.Errorf("--agent names phase %s twice", id)
		}
		if _, err := task.ParseAgentSpec(spec); err != nil {
			return "", nil, fmt.Errorf("--agent %s: %w", id, err)
		}
		named[id] = spec
	}
	if plain != "" {
		if _, err := task.ParseAgentSpec(plain); err != nil {
			return "", nil, err
		}
	}
	byPhase = map[string]string{}
	for _, ph := range phases {
		if a := firstNonEmpty(named[ph.ID], ph.Agent, plain); a != "" {
			byPhase[ph.ID] = a
		}
	}
	return plain, byPhase, nil
}

// runInitiative starts the runners of the phases of initiative slug that
// are not done or running, in dependency order, and records each on its
// phase's request. Every check runs before the first spawn. It holds the
// project's milestone lock, so two runs never lay out the phases at once.
func runInitiative(ctx context.Context, out io.Writer, r *runner.Runner, o stageRun, agents []string, slug, by string, dryRun bool) error {
	p, err := resolveProject(r.Store, o.Project, o.Cwd)
	if err != nil {
		return err
	}
	if p.Reserved {
		return fmt.Errorf("project %s is still being set up", p.Name)
	}
	unlock, err := r.Store.LockProject(p.Name, "milestone")
	if err != nil {
		return err
	}
	defer unlock()
	tasks, err := r.Store.List()
	if err != nil {
		return err
	}
	run, err := project.PrepareInitiativeRun(ctx, r.Store, p, slug, tasks, branchTaken(ctx, p.Path))
	if err != nil {
		return err
	}
	plain, byPhase, err := phaseAgents(run.Pack.Phases, agents)
	if err != nil {
		return err
	}
	o.Agent = plain
	if dryRun {
		return printWaves(out, p, run, byPhase)
	}
	if err := run.PackRefusal(); err != nil {
		return err
	}
	if by == "" {
		by = project.Approver(ctx, p.Path)
	}
	if err := project.CheckBy(by); err != nil {
		return err
	}
	agent := o.Agent
	if agent == "" {
		kind, found := r.Config.Kinds[project.RequestKindCode]
		if !found {
			return fmt.Errorf("the config defines no kind %q for the phases of %s", project.RequestKindCode, run.Initiative.Slug)
		}
		agent = kind.Agent
	}
	if _, err := task.ParseAgentSpec(agent); err != nil {
		return err
	}
	byNode := map[string]*task.Task{}
	spawned, live := 0, 0
	for _, st := range run.Steps {
		label := st.Phase.ID + " " + st.Phase.Ticket
		if kept := firstTask(st.Done, st.Live); kept != nil {
			byNode[st.Node.ID] = kept
			line := fmt.Sprintf("kept %s: %s is %s", label, kept.ID, kept.Status)
			if st.Live != nil {
				live++
				if kept.Status == task.Queued {
					// Its dependencies may all be done with the follow-up that
					// starts it lost; settling starts it then.
					if err := r.Settle(ctx, kept.ID); err != nil {
						return fmt.Errorf("settle %s: %w; the %d runner(s) above were spawned", kept.ID, err, spawned)
					}
					if t, err := r.Store.Get(kept.ID); err == nil && t.Status != task.Queued {
						line += ", now " + string(t.Status)
					}
				}
			}
			fmt.Fprintln(out, line)
			if st.Note != "" {
				o.Warn(st.Note)
			}
			if err := project.LinkPhase(r.Store, p.Name, run, st, kept, time.Now()); err != nil {
				o.Warn(fmt.Sprintf("warning: %s runs %s, but its request does not record it: %v", kept.ID, label, err))
			}
			if st.ReviewMissing {
				// The review queued with the runner was lost: its queue
				// failed, or an earlier run stopped before it.
				fmt.Fprintf(out, "phase %s takes a review (%s), and %s has none: queuing it\n", label, st.ReviewWhy, kept.ID)
				if id := queueReview(ctx, out, r, o.Warn, kept); id != "" {
					if err := project.RecordPhaseReview(r.Store, p.Name, run, st, kept, id, by, time.Now()); err != nil {
						o.Warn(fmt.Sprintf("warning: review %s of %s is queued, but the record does not name it: %v", id, kept.ID, err))
					}
				}
			}
			continue
		}
		if q := st.Replace; q != nil {
			// A waiting runner has done no work and made no branch. Stopping
			// it fails what waits on it, which this run replaces too.
			if _, err := r.Stop(ctx, q.ID, false); err != nil {
				return fmt.Errorf("replace %s: stop %s: %w; the %d runner(s) above were spawned", label, q.ID, err, spawned)
			}
		}
		if st.Note != "" {
			o.Warn(st.Note)
		}
		if t := st.Ended; t != nil {
			reason, _, _ := strings.Cut(t.Error, "\n")
			line := fmt.Sprintf("phase %s runs again: %s %s", label, t.ID, t.Status)
			if reason = oneLineText(reason); reason != "" {
				line += " (" + reason + ")"
			}
			fmt.Fprintln(out, line)
		}
		po := o
		po.Agent = byPhase[st.Phase.ID]
		t, err := spawnPhase(ctx, out, r, po, p, run, st, byNode, by)
		if err != nil {
			if spawned > 0 || st.Replace != nil {
				return fmt.Errorf("phase %s: %w; the %d runner(s) above were spawned: run the initiative again for the rest", label, err, spawned)
			}
			return fmt.Errorf("phase %s: %w", label, err)
		}
		byNode[st.Node.ID] = t
		spawned++
	}
	switch {
	case spawned == 0 && live > 0:
		_, err := fmt.Fprintf(out, "no phase of %s failed or is missing; nothing to run again\n", run.Initiative.Slug)
		return err
	case spawned == 0:
		_, err := fmt.Fprintf(out, "every phase of %s is done; merge their branches through your pull requests, then: hrk project initiative close %s --project %s\n",
			run.Initiative.Slug, run.Initiative.Slug, p.Name)
		return err
	}
	fmt.Fprintf(out, "initiative %s of %s runs %d phase runner(s) from %s; once every phase is merged: hrk project initiative close %s --project %s\n",
		run.Initiative.Slug, p.Name, spawned, run.PackPath, run.Initiative.Slug, p.Name)
	parallelNote(r.Store, p.Name, o.Warn)
	return nil
}

// spawnPhase spawns the runner of phase step st after the runners of the
// phases it depends on, then its review when the phase takes one, and
// records them on the phase's request.
func spawnPhase(ctx context.Context, out io.Writer, r *runner.Runner, o stageRun, p state.Project, run project.InitiativeRun,
	st project.PhaseStep, byNode map[string]*task.Task, by string,
) (*task.Task, error) {
	ps, err := project.StartPhase(r.Store, p.Name, run, st, by, time.Now())
	if err != nil {
		return nil, err
	}
	so := o
	so.After = nil
	for _, d := range st.Node.DependsOn {
		so.After = append(so.After, byNode[d].ID)
	}
	t, err := spawnRequestWork(ctx, r, so, p, ps.RequestStart, "", st.TaskNode())
	if err != nil {
		if uerr := project.UndoPhaseStart(r.Store, p.Name, ps); uerr != nil {
			o.Warn(fmt.Sprintf("warning: the start claim on %s stays: %v; record where it stands: hrk project request set %s ready --project %s", st.Phase.Ticket, uerr, st.Phase.Ticket, p.Name))
		}
		return nil, err
	}
	if st.Replace != nil {
		fmt.Fprintf(out, "replaced %s: %s → %s\n", project.PhaseLabel(run.Initiative.Slug, st.Phase.ID), st.Replace.ID, t.ID)
	}
	fmt.Fprintln(out, spawnLine(t))
	reviewID := ""
	if ps.Review {
		reviewID = queueReview(ctx, out, r, o.Warn, t)
	}
	if err := project.RecordPhaseWork(r.Store, p.Name, ps, t, reviewID); err != nil {
		return t, fmt.Errorf("%s started, but the record does not name it: %w", t.ID, err)
	}
	review := "no review"
	if ps.Review {
		review = "reviewed (" + ps.ReviewWhy + ")"
	}
	after := ""
	if len(so.After) > 0 {
		after = ", after " + strings.Join(so.After, ", ")
	}
	fmt.Fprintf(out, "phase %s %s of %s is in-progress: code runner %s on branch %s from %s%s, %s; it commits the card as %s first\n",
		st.Phase.ID, st.Phase.Ticket, run.Initiative.Slug, t.ID, ps.Branch, ps.Base, after, review, ps.Card)
	if st.CardNote != "" {
		fmt.Fprintln(out, "note: "+st.CardNote)
	}
	return t, nil
}

func firstTask(ts ...*task.Task) *task.Task {
	for _, t := range ts {
		if t != nil {
			return t
		}
	}
	return nil
}

// printWaves writes what run would do, wave by wave: a wave holds the
// phases whose dependencies are all in earlier waves.
func printWaves(out io.Writer, p state.Project, run project.InitiativeRun, agents map[string]string) error {
	fmt.Fprintf(out, "initiative %s of %s: approved pack %s, phases cut from %s\n", run.Initiative.Slug, p.Name, run.PackPath, run.Base)
	waves := 0
	for _, st := range run.Steps {
		waves = max(waves, st.Wave)
	}
	for w := 1; w <= waves; w++ {
		fmt.Fprintf(out, "wave %d:\n", w)
		for _, st := range run.Steps {
			if st.Wave != w {
				continue
			}
			ph := st.Phase
			line := fmt.Sprintf("  %s %s %s: ", ph.ID, ph.Ticket, oneLineText(ph.Title))
			if kept := firstTask(st.Done, st.Live); kept != nil {
				line += "kept, " + kept.ID + " is " + string(kept.Status)
				if st.ReviewMissing {
					line += ", its review is missing: run queues it (" + st.ReviewWhy + ")"
				}
			} else {
				switch {
				case st.Replace != nil:
					line += "replaces waiting " + st.Replace.ID + ", "
				case st.Ended != nil:
					line += "runs again after " + st.Ended.ID + " " + string(st.Ended.Status) + ", "
				}
				line += "starts on " + st.Branch + " from " + firstNonEmpty(st.Base, run.Base)
				if len(ph.DependsOn) > 0 {
					line += " after " + strings.Join(ph.DependsOn, ", ")
				}
				if st.Review {
					line += ", reviewed (" + st.ReviewWhy + ")"
				} else {
					line += ", no review"
				}
				if a := agents[ph.ID]; a != "" {
					line += ", agent " + a
				}
				line += ", commits card " + st.Card
				if st.CardNote != "" {
					line += ", " + st.CardNote
				}
			}
			fmt.Fprintln(out, line)
			if st.Note != "" {
				fmt.Fprintln(out, "  "+st.Note)
			}
		}
	}
	if run.PackOffBase != "" && run.Starts() {
		fmt.Fprintf(out, "warning: run would refuse now: each phase is cut from %s, and %s\n", run.Base, run.PackOffBase)
	}
	if note := project.DependentNote(run.Pack.Phases, run.Base); note != "" {
		fmt.Fprintln(out, note)
	}
	_, err := fmt.Fprintln(out, "dry run: nothing was started or recorded")
	return err
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func newInitiativeCloseCommand() *cobra.Command {
	var name, by string
	cmd := &cobra.Command{
		Use:   "close <slug>",
		Short: "Record an initiative done once every phase is merged",
		Long: "close first runs cleanup's merged check on the project's finished runners (fetching " +
			"origin), which marks the request of each phase whose branch is merged into the base as " +
			"merged, as cleanup does. It then needs every phase of the approved pack to have a done " +
			"runner and a merged or released request, and refuses with the list of what is missing. It " +
			"moves the epic and each ready scope request the approved pack took in to merged, records " +
			"the initiative closed and commits the records on the current branch, which must not be the " +
			"base. It creates no release branch and never touches the changelog: release notes publish " +
			"the merged requests. A closed initiative runs nothing more and takes no new pack, outcome or " +
			"scope change.",
		Example: `  hrk project initiative close ai-agent`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			cwd, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("find the current folder: %w", err)
			}
			r, err := openRunner()
			if err != nil {
				return err
			}
			return closeInitiative(cmd.Context(), cmd.OutOrStdout(), r, stageRun{Project: name, Cwd: cwd}, args[0], by)
		},
	}
	cmd.Flags().StringVar(&name, "project", "", "project of the initiative (default: the project holding the current folder, else the only one)")
	cmd.Flags().StringVar(&by, "by", "", "who closed it, kept with the decision (default: git's author name in the project)")
	return cmd
}

// closeInitiative records initiative slug closed once its phases are
// merged, after cleanup's merged check moved the merged ones. It holds the
// project's milestone lock, as run does.
func closeInitiative(ctx context.Context, out io.Writer, r *runner.Runner, o stageRun, slug, by string) error {
	p, err := resolveProject(r.Store, o.Project, o.Cwd)
	if err != nil {
		return err
	}
	if p.Reserved {
		return fmt.Errorf("project %s is still being set up", p.Name)
	}
	unlock, err := r.Store.LockProject(p.Name, "milestone")
	if err != nil {
		return err
	}
	defer unlock()
	if by == "" {
		by = project.Approver(ctx, p.Path)
	}
	c, err := project.CloseInitiative(ctx, r.Store, p, project.InitiativeCloseOptions{
		Slug: slug, By: by, Now: time.Now(),
		Settle: func(runners []*task.Task) {
			for _, t := range runners {
				if t.Status == task.Done {
					// A done report whose move to in-review failed moves now.
					_, _ = project.RequestWorkDone(r.Store, t)
				}
			}
			_, _ = r.Cleanable(ctx, runner.Owners{Owner: task.ProjectOwner(p.Name)}, true)
		},
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "initiative %s of %s is closed: %s merged", c.Slug, p.Name, strings.Join(c.Phases, ", "))
	if len(c.Settled) > 0 {
		fmt.Fprintf(out, "; %s merged with it", strings.Join(c.Settled, ", "))
	}
	fmt.Fprintln(out)
	if c.Commit != "" {
		fmt.Fprintf(out, "records committed in %s on the current branch", c.Commit)
		if c.EpicCard != "" {
			fmt.Fprintf(out, ", with the card of epic %s (%s)", c.Epic, c.EpicCard)
		}
		fmt.Fprintln(out)
	}
	_, err = fmt.Fprintln(out, "no release branch and no changelog entry: release notes publish the merged requests")
	return err
}
