package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/harness"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// mainListHelp describes hrk main list in the help of hrk main.
const mainListHelp = "hrk main list prints a row for each main the kit knows, its newest session " +
	"that can be resumed: the folder it runs in, its --name label, its agent, the Claude config " +
	"folder its transcript is in, the start of its session id, its last activity, its state and " +
	"the command that resumes it. registered means the kit knows the session and its transcript " +
	"is there, or not recorded yet: a main's transcript, and so its config folder and activity, " +
	"show after its first turn; stale means the recorded transcript or its folder is gone (pass the new folder " +
	"with --claude-config, or the transcript's path). The column does not tell whether a session " +
	"is open in some terminal: hrk doctor, run inside a pane, tells whether that pane's main " +
	"gets its news. A folder marked (inferred) was read back from the transcript path and may " +
	"be wrong. Without --all it lists the mains of the current repository, of the projects they " +
	"attach and of those projects' repositories. It only reads: it changes no state, takes no " +
	"lock and starts nothing."

// runMainList is hrk main list. It is no subcommand: cobra would then take
// the list of hrk main --exec --resume list, a Claude session named list,
// for it.
func runMainList(cmd *cobra.Command, all bool) error {
	dir, err := stateDir()
	if err != nil {
		return err
	}
	s := state.OpenForRead(dir)
	sessions, readErr := s.ReadMainSessions()
	if !all {
		owner, _ := runner.MainOwner(s, os.Getenv)
		sessions = repositoryMains(s, sessions, task.OwnerRoot(cmp.Or(owner, folderOwner(cmd))))
	}
	mains := mainRows(sessions)
	if readErr != nil {
		if len(mains) == 0 {
			return readErr
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v\n", readErr)
	}
	if len(mains) == 0 {
		_, err := fmt.Fprintln(cmd.OutOrStdout(), "no main session is registered here; hrk main list --all lists every one")
		return err
	}
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "FOLDER\tLABEL\tAGENT\tCONFIG\tSESSION\tACTIVE\tSTATE\tRESUME")
	for _, row := range mains {
		m := row.MainSession
		folder, exact := mainFolder(m)
		shown := folder
		if !exact {
			shown += " (inferred)"
		}
		_, label := task.SplitOwner(m.Owner)
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", shown, label, cmp.Or(string(m.Harness), "claude"), mainConfigShown(m),
			m.ID[:min(8, len(m.ID))], mainActivity(m), row.state, mainResumeCommand(m, folder))
	}
	return w.Flush()
}

// mainRow is a session a main's row shows, and its state.
type mainRow struct {
	state.MainSession
	state string
}

// mainRows gives each main, a harness and owner, its row. Sessions are
// oldest first: Claude's are the legacy records, without a harness, newest
// last, and so are the typed ones. A session without an owner stands alone.
func mainRows(sessions []state.MainSession) []mainRow {
	var groups [][]state.MainSession
	for _, m := range sessions {
		i := slices.IndexFunc(groups, func(g []state.MainSession) bool {
			return g[0].Harness == m.Harness && g[0].Owner == m.Owner && m.Owner != ""
		})
		if i < 0 {
			groups = append(groups, []state.MainSession{m})
		} else {
			groups[i] = append(groups[i], m)
		}
	}
	var out []mainRow
	for _, g := range groups {
		out = append(out, pickMainRow(g))
	}
	return out
}

// pickMainRow picks the row of one main's sessions, oldest first, without
// taking any lock: the newest whose transcript is there, else the newest
// with a transcript at all, stale because it is gone, else the newest, a
// launch before its first turn, which has none yet. A transcript that cannot
// be read for another reason than being gone is not stale.
func pickMainRow(sessions []state.MainSession) mainRow {
	newest := func(keep func(state.MainSession) bool) (state.MainSession, bool) {
		for _, m := range slices.Backward(sessions) {
			if keep(m) {
				return m, true
			}
		}
		return state.MainSession{}, false
	}
	there := func(m state.MainSession) bool {
		_, err := os.Stat(m.Transcript)
		return m.Transcript != "" && !missing(err)
	}
	if m, ok := newest(there); ok {
		return mainRow{m, "registered"}
	}
	if m, ok := newest(func(m state.MainSession) bool { return m.Transcript != "" }); ok {
		return mainRow{m, "stale"}
	}
	return mainRow{sessions[len(sessions)-1], "registered"}
}

// missing reports whether err says a path is gone: it does not exist, or a
// folder on its way is now a file.
func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// repositoryMains keeps the mains of root, labelled or not, and those of the
// projects they attach: the project's own owner and the mains of its
// repository.
func repositoryMains(s *state.Store, mains []state.MainSession, root string) []state.MainSession {
	projects := s.MainProjects(root)
	for _, m := range mains {
		if task.OwnerRoot(m.Owner) == root {
			projects = append(projects, s.MainProjects(m.Owner)...)
		}
	}
	owners := []string{root}
	for _, name := range projects {
		owners = append(owners, task.ProjectOwner(name))
		if p, err := s.ProjectByName(name); err == nil && p.Path != "" {
			owners = append(owners, p.Path)
		}
	}
	return slices.DeleteFunc(mains, func(m state.MainSession) bool {
		return !slices.Contains(owners, task.OwnerRoot(m.Owner))
	})
}

// mainFolder is the folder a main runs in, and whether it is known exactly.
// A Claude transcript names only its project folder, the folder with every
// character but letters and digits turned into a dash: the owner's root when
// it has that name, else a guess that reads every other dash as a slash,
// below the owner's root when the name starts with the root's.
func mainFolder(m state.MainSession) (string, bool) {
	if harness.MainUsesExtension(m.Harness) {
		return m.Cwd, m.Cwd != ""
	}
	project, root := filepath.Base(filepath.Dir(m.Transcript)), task.OwnerRoot(m.Owner)
	if m.Transcript == "" {
		// A launch before its first turn: hrk main ran in the owner's repository.
		if filepath.IsAbs(root) {
			return root, true
		}
		return "?", false
	}
	if !filepath.IsAbs(root) {
		return strings.ReplaceAll(project, "-", "/"), false
	}
	if claudeProjectDir(root) == project {
		return root, true
	}
	if rest, ok := strings.CutPrefix(project, claudeProjectDir(root)+"-"); ok {
		return filepath.Join(root, strings.ReplaceAll(rest, "-", "/")), false
	}
	return strings.ReplaceAll(project, "-", "/"), false
}

// mainConfigShown is the Claude config folder of a main, ~ for the home
// folder, or - when it is not Claude's or not known.
func mainConfigShown(m state.MainSession) string {
	config := claudeConfigOf(m.Transcript)
	if harness.MainUsesExtension(m.Harness) || config == "" {
		return "-"
	}
	if home, err := os.UserHomeDir(); err == nil {
		if rest, ok := strings.CutPrefix(config, home+string(filepath.Separator)); ok {
			return "~/" + rest
		}
	}
	return config
}

// mainActivity is when the main's transcript last changed, else when its
// registry record did, or -.
func mainActivity(m state.MainSession) string {
	at := m.UpdatedAt
	if info, err := os.Stat(m.Transcript); err == nil && m.Transcript != "" {
		at = info.ModTime()
	}
	if at.IsZero() {
		return "-"
	}
	return at.Local().Format(time.DateTime[:16])
}

// mainResumeCommand is the command that resumes the main from folder.
func mainResumeCommand(m state.MainSession, folder string) string {
	agent := ""
	if harness.MainUsesExtension(m.Harness) {
		agent = " --agent " + string(m.Harness)
	}
	return "cd " + harness.ShellQuote(folder) + " && hrk main" + agent + " --exec --resume " + harness.ShellQuote(m.ID)
}
