package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/state"
)

func newProjectAdoptCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "adopt",
		Short: "Take over a running repository that already has its own way of working, as a live project",
		Long: "A live project is a repository that already runs in production. It has no spec or " +
			"pack to approve: its own docs stand in for them, so its gates pass, and discovery " +
			"stages, change requests, gate outcomes, milestones and graduation do not apply. Survey " +
			"the repository with facts, register it, record its process standard, then make it " +
			"live with finish.",
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newProjectAdoptFactsCommand(), newProjectAdoptFinishCommand())
	return cmd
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
			"names of tracked files that look like secrets, never their contents. It spawns nothing and " +
			"writes nothing: no file, record or registry entry. It reads the registry file alone and never " +
			"creates, locks or migrates the kit's state folder; a registry it cannot read only warns.",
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
			return printFacts(cmd.OutOrStdout(), f, asJSON)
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

func newProjectAdoptFinishCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "finish [name]",
		Short: "Turn a registered project into a live project",
		Long: "finish records that the project is live, with the commit at HEAD of its main checkout " +
			"and the time, then commits the kit's rendered records (handbook/product/project.md and " +
			"the files beside it) alone. It refuses while the process standard misses a required " +
			"item, counting the files a new project's scaffold milestone would write as missing; " +
			"while a milestone is in progress or a runner of a discovery stage, a change request or " +
			"graduation has not ended; while the project's folder is gone or is not a git " +
			"repository; and while the main checkout is busy, on a detached HEAD, or on the base " +
			"branch (branch.base in the process standard, else origin's HEAD, else a local main or " +
			"master), which takes merged work only. It also refuses while it cannot tell the base " +
			"branch. A live project has no gate outcome or milestone, so run finish again to commit " +
			"its later record changes (decisions, backlog, team, dependencies, change requests, " +
			"handbook adoption), or the records a failed commit left out.",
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
			d, err := project.AdoptFinish(cmd.Context(), store, p.Name, time.Now())
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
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
			_, err = fmt.Fprintf(out, "next: hrk project status %s\n", p.Name)
			return err
		},
	}
}
