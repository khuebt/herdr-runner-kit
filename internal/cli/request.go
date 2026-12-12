package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

func newProjectRequestCommand() *cobra.Command {
	var o project.RequestOptions
	var run stageRun
	var stdin bool
	cmd := &cobra.Command{
		Use:   "request <KEY> (--brief FILE | --stdin)",
		Short: "Take in a request on a live project and draft its card",
		Long: "request takes in a request on a live project by its ticket key, which must match the " +
			"project's ticket pattern (jira.key, a dash and a number) and be new to the record. It keeps " +
			"the original brief verbatim and git-ignored under original/<KEY>/ inside the request " +
			"folder (files.requests, default " + project.RequestsDir + "), " +
			"through the repository's info/exclude, and refuses before anything is written when git does " +
			"not ignore it; the brief is never committed. It records the request as intake and starts the " +
			"request runner in the main checkout, which drafts the request card into its out folder, " +
			"reports the class and the route, and lists its open questions; it commits nothing. A " +
			"project made by hrk new takes change requests instead: hrk project run change --stdin. " +
			"The kit never calls Jira.",
		Example: `  hrk project request GCD-25 --brief ~/Downloads/gcd-25.md --source "Jira GCD-25"
  pbpaste | hrk project request GCD-26 --stdin --title "Filter chats by agent" --class small
  hrk project request GCD-30 --stdin --from B3 < idea.md
  hrk project request start GCD-25
  hrk project request list`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			if stdin == (o.BriefFile != "") {
				return errors.New("give the original brief with either --brief FILE or --stdin")
			}
			if stdin {
				text, err := promptText(cmd, nil, true)
				if err != nil {
					return err
				}
				if text == "" {
					return errors.New("the brief on stdin is empty")
				}
				o.BriefText = text
			}
			o.Key = args[0]
			var err error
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
			return takeRequest(cmd.Context(), cmd.OutOrStdout(), r, run, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&run.Project, "project", "", "project to take the request for (default: the project holding the current folder, else the only one)")
	f.StringVar(&o.BriefFile, "brief", "", "file holding the original brief, kept verbatim and git-ignored in the project")
	f.BoolVar(&stdin, "stdin", false, "read the original brief from stdin")
	f.StringVar(&o.Title, "title", "", "short title of the request, committed with the record (default: the runner's)")
	f.StringVar(&o.Source, "source", "", "where the request came from, such as \"Jira GCD-25; chat 2026-12-10\", committed with the record; no contact details")
	f.StringVar(&o.Class, "class", "", "size you already know: "+strings.Join(project.RequestClasses, ", "))
	f.StringVar(&o.From, "from", "", "backlog item the request takes up, such as B3; it becomes planned, to the request")
	f.StringVar(&o.Initiative, "initiative", "", "slug of the initiative the request belongs to")
	f.StringSliceVar(&run.After, "after", nil, "start only when these tasks are done")
	f.StringVar(&run.Agent, "agent", "", "agent spec harness[:model[:effort]], overriding the report kind's default")
	f.StringVar(&run.ClaudeConfig, "claude-config", "", "Claude config folder of a Claude runner, as a path or a name such as claude2")
	f.StringVar(&run.Language, "language", "", "language of the runner's report summaries and questions")
	cmd.AddCommand(newProjectRequestStartCommand(), newProjectRequestSetCommand(), newProjectRequestListCommand(), newProjectRequestSyncCommand())
	return cmd
}

// takeRequest records a request on a live project, keeping its brief
// git-ignored, and starts its request runner. A runner that fails to
// start takes the request and its brief back.
func takeRequest(ctx context.Context, out io.Writer, r *runner.Runner, o stageRun, req project.RequestOptions) error {
	stage, err := project.LoadStage(project.RequestStage)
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
	opened, err := project.OpenRequest(ctx, r.Store, p, req)
	if err != nil {
		return err
	}
	// The request runner commits nothing: its report is held against the
	// checkout as it is now.
	head, status, err := project.CheckoutMark(ctx, p.Path)
	if err != nil {
		if derr := project.DropRequest(r.Store, p, opened); derr != nil {
			return fmt.Errorf("%w; request %s stays in intake without a runner: %v", err, opened.Request.Key, derr)
		}
		return err
	}
	t, err := spawnRequest(ctx, r, o, p, stage, h, opened)
	if err != nil {
		if derr := project.DropRequest(r.Store, p, opened); derr != nil {
			return fmt.Errorf("%w; request %s stays in intake without a runner: %v", err, opened.Request.Key, derr)
		}
		return err
	}
	key := opened.Request.Key
	fmt.Fprintf(out, "request %s taken in for %s; the original brief is kept git-ignored at %s and is never committed\n",
		key, p.Name, filepath.Join(p.Path, opened.Brief))
	if opened.From != "" {
		fmt.Fprintf(out, "backlog: %s is planned, to %s\n", opened.From, key)
	}
	fmt.Fprintln(out, spawnLine(t))
	parallelNote(r.Store, p.Name, o.Warn)
	if err := project.SetRequestTask(r.Store, p.Name, key, t.ID, head, status); err != nil {
		return fmt.Errorf("%s started for %s, but the record does not name it: %w", t.ID, key, err)
	}
	return nil
}

// spawnRequest starts the request runner, which carries the request's ticket.
func spawnRequest(ctx context.Context, r *runner.Runner, o stageRun, p state.Project, stage project.Stage, h task.Harness, opened project.RequestOpened) (*task.Task, error) {
	q := opened.Request
	rec, err := project.Load(r.Store, p.Name)
	if err != nil {
		return nil, err
	}
	if err := project.CheckRequires(ctx, p.Path, rec, stage); err != nil {
		return nil, err
	}
	data := project.NewStageData(rec, p.Path, o.Tools, "", time.Now())
	if err := project.RequestStageData(ctx, &data, p.Path, rec, q, opened.Brief); err != nil {
		return nil, err
	}
	title := q.Title
	if title == "" {
		title = stage.Title
	}
	o.Ticket = q.Key
	return spawnStage(ctx, r, o, p, stage, h, data, p.Name+" "+q.Key+": "+title)
}

func newProjectRequestStartCommand() *cobra.Command {
	var o project.RequestStartOptions
	var run stageRun
	var stdin, review bool
	cmd := &cobra.Command{
		Use:   "start <KEY> [--kind fix|code] [--review]",
		Short: "Start the work of a request on its own branch",
		Long: "start spawns the runner of a small or medium request's work, once its request runner " +
			"drafted the card: a fix or code runner carrying the ticket, in a worktree on a branch named " +
			"from branch.pattern, cut from the base branch (branch.base, else origin's HEAD). Its first " +
			"step commits <KEY>.md in the request folder (files.requests, default " + project.RequestsDir +
			"), keeping an existing default card at its path. The class " +
			"and route come from the request runner's decisions, or from request set ready. The kind is " +
			"the route's (fix, or code for code+review); an independent review runner follows when the " +
			"request is medium, its route is code+review or its card names a path that matches " +
			"review.paths, and --review turns it on or off. The request moves to in-progress, to in-review " +
			"when the runner reports done, and to merged when cleanup finds its branch merged. A large " +
			"request is refused: its work goes to an initiative. A request whose work runner ended, " +
			"in-progress or in-review, as after a failed runner or a closed pull request, starts again on " +
			"a new branch.",
		Example: `  hrk project request start GCD-25
  hrk project request start GCD-26 --kind code --review
  echo "Q1: keep the old filter as the default" | hrk project request start GCD-27 --stdin`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			var notes string
			if stdin {
				var err error
				if notes, err = promptText(cmd, nil, true); err != nil {
					return err
				}
			}
			if cmd.Flags().Changed("review") {
				o.Review = &review
			}
			o.Key = args[0]
			var err error
			if run.Cwd, err = os.Getwd(); err != nil {
				return fmt.Errorf("find the current folder: %w", err)
			}
			r, err := openRunner()
			if err != nil {
				return err
			}
			run.Warn = func(line string) { fmt.Fprintln(cmd.ErrOrStderr(), line) }
			return startRequestWork(cmd.Context(), cmd.OutOrStdout(), r, run, o, notes)
		},
	}
	f := cmd.Flags()
	f.StringVar(&run.Project, "project", "", "project of the request (default: the project holding the current folder, else the only one)")
	f.StringVar(&o.Kind, "kind", "", "runner kind: fix or code (default: the route's, code when reviewed)")
	f.BoolVar(&review, "review", false, "chain an independent review runner after the work, or --review=false to skip it (default: on for a medium request, a code+review route or a card naming a path in review.paths)")
	f.StringVar(&o.Branch, "branch", "", "name of the work's branch (default: branch.pattern filled with the key and the title)")
	f.StringVar(&o.By, "by", "", "who started it, kept with the decision (default: git's author name in the project)")
	f.BoolVar(&stdin, "stdin", false, "read notes for the runner from stdin, such as the answers to the card's open questions; they reach it as untrusted data")
	f.StringSliceVar(&run.After, "after", nil, "start only when these tasks are done")
	f.StringVar(&run.Agent, "agent", "", "agent spec harness[:model[:effort]], overriding the kind's default")
	f.StringVar(&run.ClaudeConfig, "claude-config", "", "Claude config folder of a Claude runner, as a path or a name such as claude2")
	f.StringVar(&run.Language, "language", "", "language of the runner's report summaries and questions")
	return cmd
}

// startRequestWork claims a request for its work, spawns the runner of the
// work and, when the review is on, the review runner after it, and records
// them. A runner that fails to start takes the claim back.
func startRequestWork(ctx context.Context, out io.Writer, r *runner.Runner, o stageRun, so project.RequestStartOptions, notes string) error {
	p, err := resolveProject(r.Store, o.Project, o.Cwd)
	if err != nil {
		return err
	}
	if p.Reserved {
		return fmt.Errorf("project %s is still being set up", p.Name)
	}
	if so.By == "" {
		so.By = project.Approver(ctx, p.Path)
	}
	so.Slug = func(title string) string { return runner.Slug(title, 32) }
	st, err := project.StartRequest(ctx, r.Store, p, so)
	if err != nil {
		return err
	}
	t, err := spawnRequestWork(ctx, r, o, p, st, notes, nil)
	if err != nil {
		if uerr := project.UndoRequestStart(r.Store, p.Name, st); uerr != nil {
			return fmt.Errorf("%w; request %s stays in-progress without a runner: %v", err, st.Request.Key, uerr)
		}
		return err
	}
	fmt.Fprintln(out, spawnLine(t))
	reviewID := ""
	if st.Review {
		reviewID = queueReview(ctx, out, r, o.Warn, t)
	}
	if err := project.SetRequestWork(r.Store, p.Name, st, t.ID, reviewID); err != nil {
		return fmt.Errorf("%s started for %s, but the record does not name it: %w", t.ID, st.Request.Key, err)
	}
	q := st.Request
	review := "no review"
	if st.Review {
		review = "reviewed"
	}
	if st.ReviewWhy != "" {
		review += " (" + st.ReviewWhy + ")"
	}
	fmt.Fprintf(out, "request %s of %s is in-progress (%s, %s): %s runner %s on branch %s from %s, %s; it commits the card as %s first\n",
		q.Key, p.Name, q.Class, q.Route, st.Kind, t.ID, st.Branch, st.Base, review, st.Card)
	for _, note := range st.Notes {
		fmt.Fprintln(out, note)
	}
	parallelNote(r.Store, p.Name, o.Warn)
	return nil
}

// queueReview queues the independent review runner after writer t and
// returns its id, or warns and returns "" when it could not be queued.
func queueReview(ctx context.Context, out io.Writer, r *runner.Runner, warn func(string), t *task.Task) string {
	rt, err := r.SpawnReview(ctx, runner.ReviewSpawn{Writer: t, Warn: warn})
	if err != nil {
		warn(fmt.Sprintf("warning: %s started, but its review could not be queued: %v; queue one with hrk spawn --kind code --review after it", t.ID, err))
		return ""
	}
	fmt.Fprintln(out, spawnLine(rt))
	return rt.ID
}

// spawnRequestWork spawns the runner of the work st started, in a
// worktree on st's branch from its base, carrying the request's ticket
// and node, the initiative phase it runs, when not nil.
func spawnRequestWork(ctx context.Context, r *runner.Runner, o stageRun, p state.Project, st project.RequestStart, notes string, node *task.Node) (*task.Task, error) {
	agent := o.Agent
	if agent == "" {
		kind, found := r.Config.Kinds[st.Kind]
		if !found {
			return nil, fmt.Errorf("the config defines no kind %q for the work of %s", st.Kind, st.Request.Key)
		}
		agent = kind.Agent
	}
	spec, err := task.ParseAgentSpec(agent)
	if err != nil {
		return nil, err
	}
	if _, err := r.WantsReview(st.Kind, &st.Review); err != nil {
		return nil, err
	}
	prompt, err := project.RequestWorkPrompt(spec.Harness, p.Name, st, notes)
	if err != nil {
		return nil, err
	}
	title := st.Request.Title
	if title == "" {
		title = "work of the request"
	}
	return r.Spawn(ctx, runner.SpawnOptions{
		Kind: st.Kind, Agent: o.Agent, Worktree: new(true), Branch: st.Branch, Base: st.Base,
		After: o.After, Title: p.Name + " " + st.Request.Key + ": " + title, Prompt: prompt,
		ClaudeConfig: o.ClaudeConfig, Language: o.Language, Project: p.Name, Ticket: st.Request.Key, Node: node, Warn: o.Warn,
	})
}

func newProjectRequestSetCommand() *cobra.Command {
	var o project.RequestMove
	var name string
	cmd := &cobra.Command{
		Use:   "set <KEY> <ready|backlog|rejected|merged|released>",
		Short: "Record your decision on a request: ready, backlog, rejected, merged or released",
		Long: "set moves a request as you decided. Before its work starts, a request in intake, ready, " +
			"backlog or rejected moves to ready, backlog or rejected, so a rejected request can come back; " +
			"an in-progress or in-review request goes back too once no runner of its work is at work, " +
			"as after a failed runner or a closed pull request. " +
			"ready needs a class and a route: given with --class and --route, else the ones its request " +
			"runner reported (--decision \"class -> ...\" and \"route -> ...\"); a large request takes an " +
			"initiative route, and the request runner must have reported. rejected needs --note. merged " +
			"records a ready, in-progress or in-review request whose branch was merged where cleanup did " +
			"not see it, once no runner of its work is at work; released follows merged. Nothing is " +
			"committed: the record reaches the repository with the next hrk project request sync or release notes.",
		Example: `  hrk project request set GCD-25 ready
  hrk project request set GCD-26 ready --class medium --route code+review
  hrk project request set GCD-27 rejected --note "duplicate of GCD-25"
  hrk project request set GCD-25 merged`,
		Args:      cobra.ExactArgs(2),
		ValidArgs: project.RequestMoves,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			o.Key, o.Status = strings.TrimSpace(args[0]), args[1]
			store, p, err := openProject(name)
			if err != nil {
				return err
			}
			if o.By == "" {
				o.By = project.Approver(cmd.Context(), p.Path)
			}
			set, err := project.SetRequest(store, p.Name, o)
			if err != nil {
				return err
			}
			q, out := set.Request, cmd.OutOrStdout()
			fmt.Fprintf(out, "request %s of %s is %s", q.Key, p.Name, q.Status)
			if q.Status == project.RequestReady {
				fmt.Fprintf(out, " (%s, %s)", q.Class, q.Route)
			}
			fmt.Fprintln(out, "; "+project.RecordsCommitRoute(store, p.Name))
			for _, note := range set.Notes {
				fmt.Fprintln(out, note)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&name, "project", "", projectFlagHelp)
	f.StringVar(&o.Class, "class", "", "with ready: the class, overriding the runner's: "+strings.Join(project.RequestClasses, ", "))
	f.StringVar(&o.Route, "route", "", "with ready: the route, overriding the runner's: fix, code+review or initiative:<slug>")
	f.StringVar(&o.Title, "title", "", "short title of the request, replacing the recorded one; committed with the record")
	f.StringVar(&o.By, "by", "", "who decided (default: git's author name in the project)")
	f.StringVar(&o.Note, "note", "", "a short note kept with the decision; required with rejected")
	return cmd
}

func newProjectRequestListCommand() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the requests of a live project",
		Long: "list prints every request of the project's record, oldest first: its key, status, " +
			"class, route, the day it was taken in, its latest runner and its title.",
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
			return printRequests(cmd.OutOrStdout(), rec)
		},
	}
	cmd.Flags().StringVar(&name, "project", "", "project to list (default: the project holding the current folder, else the only one)")
	return cmd
}

// printRequests writes the request ledger of rec as a table.
func printRequests(out io.Writer, rec project.Record) error {
	if len(rec.Requests) == 0 {
		hint := "take one with: hrk project request <KEY> --project " + rec.Name + " --stdin"
		if !rec.Live() {
			hint = "requests are for live projects; " + rec.Name + " takes change requests: hrk project run change --stdin"
		}
		_, err := fmt.Fprintf(out, "%s has no requests; %s\n", rec.Name, hint)
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "KEY\tSTATUS\tCLASS\tROUTE\tOPENED\tTASK\tTITLE")
	for _, q := range rec.Requests {
		opened := "-"
		if !q.Opened.IsZero() {
			opened = q.Opened.Format(time.DateOnly)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", q.Key, q.Status, orDash(q.Class), orDash(q.Route), opened,
			orDash(q.LastTask()), orDash(oneLineText(q.Title)))
	}
	return w.Flush()
}
