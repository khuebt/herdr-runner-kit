package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/state"
)

func newProjectRenderCommand() *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:   "render --check [name]",
		Short: "Check the project's record files for differences",
		Long: "render --check compares the project record with kit-owned and hand-owned files in the working tree, " +
			"using the ownership values committed at HEAD. It lists differences, exits non-zero on a difference, " +
			"and writes nothing. Without a name it uses the project holding the current folder, else the only registered project.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !check {
				return errors.New("give --check to compare the record files")
			}
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			dir, err := stateDir()
			if err != nil {
				return err
			}
			s := state.OpenForRead(dir)
			p, err := resolveReadyProject(s, name)
			if err != nil {
				return err
			}
			rec, err := project.Load(s, p.Name)
			if err != nil {
				return err
			}
			differences, err := project.RenderDifferences(cmd.Context(), p.Path, rec)
			out := cmd.OutOrStdout()
			if rec.Pending > 0 {
				fmt.Fprintf(out, "the record holds %d change(s) not yet committed\n", rec.Pending)
			}
			for _, d := range differences {
				fmt.Fprintln(out, d)
			}
			if err != nil {
				return err
			}
			if len(differences) > 0 {
				return fmt.Errorf("found %d record file difference(s)", len(differences))
			}
			_, err = fmt.Fprintln(out, "record files are up to date")
			return err
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "list differences without writing any file")
	return cmd
}

func newProjectCheckCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "check [name]",
		Short: "List what the project's process standard is missing",
		Long: "check holds the process checklist of the project's team size against " + project.ProcessPath +
			" committed at HEAD and the files committed there. It lists each missing item, required or " +
			"recommended, and the files the scaffold milestone " + project.ScaffoldMilestone + " still writes. " +
			"A missing required item blocks approve spec and milestone start " + project.ScaffoldMilestone +
			"; a missing recommended item only warns, as does a missing handbook file until the project adopts " +
			"the handbook layout with hrk project handbook apply. It exits non-zero while a required item is missing. " +
			"It prints the path runners use for new cards (files.requests, default " + project.RequestsDir +
			"), so you can check your repository's layout rules. It also warns, without failing, about " +
			"lines in the committed handbook and configured request cards that name the kit (herdr, hrk), " +
			"a runner task id or a home path. Differences in hand-owned record files also warn without failing. It changes nothing.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			store, p, err := openProject(name)
			if err != nil {
				return err
			}
			rec, err := project.Load(store, p.Name)
			if err != nil {
				return err
			}
			c, err := project.CheckProcess(cmd.Context(), p.Path, rec)
			if err != nil {
				return fmt.Errorf("read the process standard: %w", err)
			}
			printProcess(cmd.OutOrStdout(), c)
			fmt.Fprintf(cmd.OutOrStdout(), "new request cards (%s): %s\n", project.RequestsKey, c.Requests.RequestCardPath("<KEY>"))
			printNeutral(cmd.Context(), cmd.OutOrStdout(), p.Path, project.AdoptionBase(cmd.Context(), p.Path, rec))
			printRenderWarnings(cmd.Context(), cmd.OutOrStdout(), p.Path, rec)
			return c.Err()
		},
	}
}

func printRenderWarnings(ctx context.Context, out io.Writer, root string, rec project.Record) {
	differences, err := project.RenderWarnings(ctx, root, rec)
	if err != nil {
		fmt.Fprintf(out, "warning: could not check record file ownership: %v\n", err)
	}
	for _, difference := range differences {
		fmt.Fprintf(out, "warning: %s\n", difference)
	}
}

// printNeutral warns about the committed handbook and request-card
// lines that name tools, tasks or home paths.
func printNeutral(ctx context.Context, out io.Writer, root, since string) {
	found, err := project.CheckNeutral(ctx, root, since)
	if err != nil {
		fmt.Fprintf(out, "warning: could not check the handbook and request cards for tool names: %v\n", err)
		return
	}
	if len(found) == 0 {
		return
	}
	fmt.Fprintf(out, "warning: %d committed handbook or request-card line(s) name the kit, a runner task id or a home path; reword them for the team; the generated records, and the opening lines of the process standard an earlier release wrote, are rewritten at the next records commit (hrk project request sync on a live project):\n", len(found))
	for _, f := range found {
		fmt.Fprintf(out, "  %s\n", f)
	}
}

// printProcess prints the checklist the way status does, with the command
// that records the missing values.
func printProcess(out io.Writer, c project.ProcessCheck) {
	fmt.Fprintf(out, "process of %s: %s\n", c.Project, c.Summary())
	for _, line := range c.Lines() {
		fmt.Fprintf(out, "  %s\n", line)
	}
	if c.Team == "" || len(c.Missing) > 0 {
		fmt.Fprintf(out, "record: %s\n", c.SetCommand())
	}
}

func newProjectProcessCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "process",
		Short: "Record the project's process standard",
		Long: "The process standard is " + project.ProcessPath + ": the team's Jira board and key, branch, " +
			"commit and pull request naming, CI checks, definition of done and the like. It holds links, " +
			"keys, patterns and short rules only, never a secret. hrk project check lists what is missing.",
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newProjectProcessSetCommand())
	return cmd
}

func newProjectProcessSetCommand() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "set key=value...",
		Short: "Record values of the process standard and commit them",
		Long: "set writes the values into " + project.ProcessPath + " and commits that file alone in the " +
			"main checkout. An empty value removes the key. A file item takes the path where the file " +
			"lives, relative to the repository root. files.requests sets the folder for new request cards " +
			"and their ignored original briefs. A value longer than one line is joined, one over " +
			"300 characters is refused (record a link to the document instead), and one that looks like " +
			"a secret is refused. render.project, render.decisions, render.backlog and render.roadmap " +
			"take kit (default), hand or off. Ownership changes are also recorded in the decision log. " +
			"Set kit or use an empty value to return to the default owner. An existing file needs the generated marker before it can be regenerated. " +
			"A live project's roadmap always stays off. " +
			"Keys: " + strings.Join(project.ProcessKeys(), ", ") + ".",
		Example: `  hrk project process set jira.key=ABC "jira.ticket-pattern=ABC-<n>" "branch.pattern=feat/ABC-<n>-<slug>"
  hrk project process set render.roadmap=hand`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			values, err := project.ParseProcessValues(args)
			if err != nil {
				return err
			}
			store, p, err := openProject(name)
			if err != nil {
				return err
			}
			set, err := project.SetProcess(cmd.Context(), store, p.Name, values)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if set.Commit != "" {
				fmt.Fprintf(out, "recorded %d value(s) in %s; committed in %s\n", len(values), project.ProcessPath, set.Commit[:min(12, len(set.Commit))])
			} else {
				fmt.Fprintf(out, "%s already holds these values; nothing to commit\n", project.ProcessPath)
			}
			printProcess(out, set.Check)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "project", "", projectFlagHelp)
	return cmd
}

func newProjectTeamCommand() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "team <solo|small|large>",
		Short: "Set the team size the process checklist scales with",
		Long: "team records the " + project.TeamHelp + ". The process checklist hrk project check " +
			"shows follows it. Nothing is committed until the next gate outcome or milestone; on a " +
			"live project, until the next hrk project request sync or release notes.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			store, p, err := openProject(name)
			if err != nil {
				return err
			}
			rec, err := project.SetTeam(store, p.Name, args[0])
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s has team size %s; %s\n", p.Name, rec.Team, project.RecordsCommitRoute(store, p.Name))
			c, err := project.CheckProcess(cmd.Context(), p.Path, rec)
			if err != nil {
				return fmt.Errorf("read the process standard: %w", err)
			}
			printProcess(cmd.OutOrStdout(), c)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "project", "", projectFlagHelp)
	return cmd
}

// warnProcess prints the missing recommended items of p's process
// standard, which never block anything. A standard that cannot be read is
// left to status.
func warnProcess(ctx context.Context, s *state.Store, p state.Project, warn func(string)) {
	rec, err := project.Load(s, p.Name)
	if err != nil {
		return
	}
	c, err := project.CheckProcess(ctx, p.Path, rec)
	if err != nil {
		return
	}
	if w := c.Warning(); w != "" {
		warn(w)
	}
}

// printRegisteredProcess says what register found of the process standard
// and how to see the rest.
func printRegisteredProcess(cmd *cobra.Command, p state.Project, rec project.Record) error {
	c, err := project.CheckProcess(cmd.Context(), p.Path, rec)
	if err != nil {
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "process: cannot be read: %v\n", err)
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "process: %s; list it with: hrk project check %s\n", c.Summary(), p.Name)
	return err
}

func newProjectHandbookCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "handbook",
		Short: "Adopt the standard handbook layout",
		Long: "The standard handbook layout: product/ (charter, risks), foundation/ (architecture, test " +
			"strategy, conventions, workflow, process.md), adr/, runbooks/ (deployment, rollback, incident) " +
			"and process/ (onboarding, review, release), each file with its required sections. New projects " +
			"follow it from the start; a running project adopts it with apply.",
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newProjectHandbookApplyCommand())
	return cmd
}

func newProjectHandbookApplyCommand() *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "apply [name]",
		Short: "Add the missing handbook files and sections, and adopt the layout",
		Long: "apply adds each file of the layout that the project's team keeps and the project lacks, from " +
			"its template, and appends the sections an existing file under handbook/ lacks. It never " +
			"overwrites, moves or renames a file: a file at another usual path, such as " +
			"handbook/operations/deploy.md for handbook/runbooks/deployment.md or a path recorded with " +
			"hrk project process set, is kept and used instead. It commits the files it wrote alone in " +
			"the main checkout and records in the project record that the project adopted the layout: " +
			"from then on a missing handbook file follows the process checklist's level instead of only " +
			"warning. Running it again changes nothing. --dry-run prints the steps and changes nothing.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			store, p, err := openProject(name)
			if err != nil {
				return err
			}
			a, err := project.ApplyHandbook(cmd.Context(), store, p.Name, dryRun)
			out := cmd.OutOrStdout()
			for _, st := range a.Steps {
				fmt.Fprintf(out, "%s\n", st.Line())
			}
			if a.Commit != "" {
				fmt.Fprintf(out, "changed %d file(s); committed in %s\n", a.Changes(), a.Commit[:min(12, len(a.Commit))])
			}
			if err != nil {
				return err
			}
			switch {
			case dryRun && a.Changes() == 0 && !a.Adopt:
				fmt.Fprintf(out, "dry run: %s follows the handbook layout; nothing would change\n", p.Name)
			case dryRun:
				fmt.Fprintf(out, "dry run: would change %d file(s)", a.Changes())
				if a.Adopt {
					fmt.Fprint(out, " and record that the project adopted the layout")
				}
				fmt.Fprintln(out, "; nothing was changed")
			default:
				if a.Commit == "" {
					fmt.Fprintln(out, "no file to change")
				}
				if a.Adopt {
					fmt.Fprintf(out, "%s adopted the handbook layout; %s\n", p.Name, project.RecordsCommitRoute(store, p.Name))
				}
				printProcess(out, a.Check)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print what would change and change nothing")
	return cmd
}
