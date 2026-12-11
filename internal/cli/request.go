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
			"the original brief verbatim and git-ignored under " + project.RequestOriginalDir + "/<KEY>/, " +
			"through the repository's info/exclude, and refuses before anything is written when git does " +
			"not ignore it; the brief is never committed. It records the request as intake and starts the " +
			"request runner in the main checkout, which drafts the request card into its out folder, " +
			"reports the class and the route, and lists its open questions; it commits nothing. A " +
			"project made by hrk new takes change requests instead: hrk project run change --stdin. " +
			"The kit never calls Jira.",
		Example: `  hrk project request GCD-25 --brief ~/Downloads/gcd-25.md --source "Jira GCD-25"
  pbpaste | hrk project request GCD-26 --stdin --title "Filter chats by agent" --class small
  hrk project request GCD-30 --stdin --from B3 < idea.md
  hrk project request set GCD-25 ready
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
	cmd.AddCommand(newProjectRequestSetCommand(), newProjectRequestListCommand())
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
	t, err := spawnRequest(ctx, r, o, p, stage, h, opened.Request)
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

// spawnRequest starts the request runner of q, which carries q's ticket.
func spawnRequest(ctx context.Context, r *runner.Runner, o stageRun, p state.Project, stage project.Stage, h task.Harness, q project.Request) (*task.Task, error) {
	rec, err := project.Load(r.Store, p.Name)
	if err != nil {
		return nil, err
	}
	if err := project.CheckRequires(ctx, p.Path, rec, stage); err != nil {
		return nil, err
	}
	data := project.NewStageData(rec, p.Path, o.Tools, "", time.Now())
	if err := project.RequestStageData(ctx, &data, p.Path, rec, q); err != nil {
		return nil, err
	}
	title := q.Title
	if title == "" {
		title = stage.Title
	}
	o.Ticket = q.Key
	return spawnStage(ctx, r, o, p, stage, h, data, p.Name+" "+q.Key+": "+title)
}

func newProjectRequestSetCommand() *cobra.Command {
	var o project.RequestMove
	var name string
	cmd := &cobra.Command{
		Use:   "set <KEY> <ready|backlog|rejected>",
		Short: "Record your decision on a request: ready, backlog or rejected",
		Long: "set moves a request in intake, ready, backlog or rejected as you decided, so a rejected " +
			"request can come back. ready needs a class and a route: given with --class and --route, else " +
			"the ones its request runner reported (--decision \"class -> ...\" and \"route -> ...\"); a " +
			"large request takes an initiative route, and the request runner must have reported. " +
			"rejected needs --note. A request whose work started is moved by the kit. Nothing is " +
			"committed: the record reaches the repository when hrk project adopt finish runs again.",
		Example: `  hrk project request set GCD-25 ready
  hrk project request set GCD-26 ready --class medium --route code+review
  hrk project request set GCD-27 rejected --note "duplicate of GCD-25"`,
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
