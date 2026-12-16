package cli

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/harness"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

func newMainListCommand() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "list [--all]",
		Short: "List the main sessions the kit knows, with the command that resumes each",
		Long: "main list prints a row for each main the kit knows: its newest session that " +
			"can be resumed, and the session it runs when that is another: the folder it runs in, " +
			"its --name label, its agent, the Claude config folder its transcript is in, the start " +
			"of its session id, its last activity, its state and the command that resumes it. " +
			"running is shown only on positive evidence: the Claude process hrk main --exec " +
			"recorded with that session (or one a /clear linked to it) still runs. stale means " +
			"its recorded transcript is gone. registered means the kit knows the session, " +
			"nothing more: it may run or not. To tell whether a pane's main gets its news, run " +
			"hrk doctor in that pane. A folder marked (inferred) was read back from the transcript " +
			"path and may be wrong. Without --all it lists the mains of the current repository, " +
			"of the projects they attach and of those projects' repositories. It only reads: it " +
			"changes no state, takes no lock and starts nothing.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := stateDir()
			if err != nil {
				return err
			}
			s := state.OpenForRead(dir)
			sessions, err := s.ReadMainSessions()
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v\n", err)
			}
			if !all {
				owner, _ := runner.MainOwner(s, os.Getenv)
				sessions = repositoryMains(s, sessions, task.OwnerRoot(cmp.Or(owner, folderOwner(cmd))))
			}
			mains := mainRows(s, sessions)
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
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "list the mains of every owner")
	return cmd
}

// mainRow is a session a main's row shows, and its state.
type mainRow struct {
	state.MainSession
	state string
}

// mainRows gives each main, a harness and owner, its rows. Sessions are
// oldest first: Claude's are the legacy records, without a harness, newest
// last, and so are the typed ones. A session without an owner stands alone.
func mainRows(s *state.Store, sessions []state.MainSession) []mainRow {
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
		out = append(out, pickMainRows(s, g)...)
	}
	return out
}

// pickMainRows picks the rows of one main's sessions, oldest first, without
// taking any lock. The session to resume is the newest whose transcript
// exists, else the newest with a transcript at all (stale: it is gone), else
// the newest: a launch before its first turn, which has none yet, never hides
// a session that can be resumed. A running session, when it is another, gets
// a row too. running needs positive evidence: the live record of a Claude
// main names this session (or one a /clear or a park linked to it), and its
// process, PID and start time, still runs. Anything else is registered: a pi
// or omp main, a record that names no session, as an older version wrote or
// a resume by name does, a main started without --exec, or one that is not
// recorded because another main of its owner was recorded first.
func pickMainRows(s *state.Store, sessions []state.MainSession) []mainRow {
	newest := func(keep func(state.MainSession) bool) (state.MainSession, bool) {
		for _, m := range slices.Backward(sessions) {
			if keep(m) {
				return m, true
			}
		}
		return state.MainSession{}, false
	}
	exists := func(m state.MainSession) bool {
		_, err := os.Stat(m.Transcript)
		return m.Transcript != "" && err == nil
	}
	m := sessions[len(sessions)-1]
	if pick, ok := newest(exists); ok {
		m = pick
	} else if pick, ok := newest(func(m state.MainSession) bool { return m.Transcript != "" }); ok {
		m = pick
	}
	row := mainRow{m, "registered"}
	if m.Transcript != "" && !exists(m) {
		row.state = "stale"
	}
	run, ok := runningSession(s, sessions)
	switch {
	case !ok:
		return []mainRow{row}
	case run.ID == m.ID:
		return []mainRow{{m, "running"}}
	default:
		return []mainRow{{run, "running"}, row}
	}
}

// runningSession is the newest of a Claude main's sessions that its live
// record shows running, if any.
func runningSession(s *state.Store, sessions []state.MainSession) (state.MainSession, bool) {
	m := sessions[0]
	if harness.MainUsesExtension(m.Harness) || m.Owner == "" {
		return state.MainSession{}, false
	}
	live, ok, err := s.ReadMainLive(m.Owner)
	if err != nil || !ok || live.SessionID == "" || harness.MainUsesExtension(live.Harness) || live.Harness == "" {
		return state.MainSession{}, false
	}
	if alive, err := processAlive(live.PID, live.ProcessStart); err != nil || !alive {
		return state.MainSession{}, false
	}
	for _, m := range slices.Backward(sessions) {
		if m.ID == live.SessionID || s.MainSessionParkedFrom(m.ID) == live.SessionID {
			return m, true
		}
	}
	return state.MainSession{}, false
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
