package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/state"
)

func newProjectAdoptCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "adopt",
		Short: "Take over a running repository that already has its own way of working",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(newProjectAdoptFactsCommand())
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
			"writes nothing: no file, record or registry entry.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			arg := ""
			if len(args) == 1 {
				arg = args[0]
			}
			dir, name, err := factsTarget(arg)
			if err != nil {
				return err
			}
			f, err := project.ReadFacts(cmd.Context(), dir, commits)
			if err != nil {
				return err
			}
			f.Project = name
			return printFacts(cmd.OutOrStdout(), f, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the facts as JSON")
	cmd.Flags().IntVar(&commits, "commits", project.DefaultFactsCommits, "recent commits read for the ticket key share and the merge style")
	return cmd
}

// factsTarget returns the folder facts reads and the registered project's
// name, "" for an unregistered repository. arg is a registered project's
// name, else a path; "" is the current folder. It reads the registry only
// when the state folder already exists, so facts never creates it.
func factsTarget(arg string) (dir, name string, err error) {
	store, err := existingStore()
	if err != nil {
		return "", "", err
	}
	if arg != "" && store != nil {
		p, err := store.ProjectByName(arg)
		switch {
		case err == nil && p.Reserved:
			return "", "", fmt.Errorf("project %s is still being set up", p.Name)
		case err == nil:
			return p.Path, p.Name, nil
		case !errors.Is(err, state.ErrUnknownProject):
			return "", "", err
		}
	}
	dir = arg
	if dir == "" {
		if dir, err = os.Getwd(); err != nil {
			return "", "", fmt.Errorf("find the current folder: %w", err)
		}
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return "", "", fmt.Errorf("%q is neither a registered project nor a folder", arg)
	}
	if store != nil {
		if p, ok, err := store.ProjectFor(dir); err != nil {
			return "", "", err
		} else if ok {
			name = p.Name
		}
	}
	return dir, name, nil
}

// existingStore opens the state folder when it exists, nil when it does
// not.
func existingStore() (*state.Store, error) {
	dir, err := stateDir()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return openStore()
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
