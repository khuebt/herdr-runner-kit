package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/state"
)

func newProjectCheckCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "check [name]",
		Short: "List what the project's process standard is missing",
		Long: "check holds the process checklist of the project's team size against " + project.ProcessPath +
			" committed at HEAD and the files committed there. It lists each missing item, required or " +
			"recommended, and the files the scaffold milestone " + project.ScaffoldMilestone + " still writes. " +
			"A missing required item blocks approve spec and milestone start " + project.ScaffoldMilestone +
			"; a missing recommended item only warns. It exits non-zero while a required item is missing. " +
			"It changes nothing.",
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
			return c.Err()
		},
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
			"lives, relative to the repository root. A value longer than one line is joined, one over " +
			"300 characters is refused (record a link to the document instead), and one that looks like " +
			"a secret is refused. Keys: " + strings.Join(project.ProcessKeys(), ", ") + ".",
		Example: `  hrk project process set jira.key=ABC "jira.ticket-pattern=ABC-<n>" "branch.pattern=feat/ABC-<n>-<slug>"`,
		Args:    cobra.MinimumNArgs(1),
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
			"shows follows it. Nothing is committed until the next gate outcome or milestone.",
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
			fmt.Fprintf(cmd.OutOrStdout(), "%s has team size %s; committed with the next gate outcome or milestone\n", p.Name, rec.Team)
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
