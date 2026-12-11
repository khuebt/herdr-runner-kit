package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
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
			project.InitiativesDir + "/<slug>/pack-v<n>/, says what changes against the live release, " +
			"in which migration order, how it rolls out and back, and in which phases. The user owns its " +
			"gate: approve, changes and reject record their outcome, bound to the content of the pack " +
			"folder, so a changed pack reopens the gate, and so does a later request of class scope " +
			"for the initiative.",
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newInitiativePackCommand(),
		newInitiativeGateCommand("approve"), newInitiativeGateCommand("changes"), newInitiativeGateCommand("reject"),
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
			"version under " + project.InitiativesDir + "/<slug>/pack-v<n>/ and commits it on the " +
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
	fmt.Fprintf(out, "it writes %s/ and commits it on the current branch; then ask the user to read it and decide: hrk project initiative approve|changes|reject %s --by <name>\n",
		project.InitiativePackDir(slug, opened.Version), slug)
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
	project.DeltaPackStageData(ctx, r.Store, &data, p.Path, opened)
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
		fmt.Fprintf(out, "phases: %d in %s/%s\n", d.Phases, d.Folder, project.DeltaPackFile)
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
	if t != nil && t.Herdr.PaneID != "" && !t.Herdr.Closed && t.Status != task.Stopped {
		msg := fmt.Sprintf("The user requested changes to initiative %s pack %s. Feedback:\n\n%s\n\nWrite the revision as %s/, commit it on the current branch and report again; leave committed pack folders unchanged.",
			d.Slug, d.Version, feedback, project.InitiativePackDir(d.Slug, versionOf(d.Version)+1))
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
			"and the phases of its highest committed pack, or why they do not check.",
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
			_, err = io.WriteString(cmd.OutOrStdout(), st.Text(rec.Name))
			return err
		},
	}
	cmd.Flags().StringVar(&name, "project", "", "project of the initiative (default: the project holding the current folder, else the only one)")
	return cmd
}
