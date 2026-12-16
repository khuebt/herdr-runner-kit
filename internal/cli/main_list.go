package cli

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/harness"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
	"github.com/khuebt/herdr-runner-kit/internal/wait"
)

func newMainListCommand() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "list [--all]",
		Short: "List the main sessions the kit knows, with the command that resumes each",
		Long: "main list prints one row per main session the kit knows, its newest " +
			"registered session: the folder it runs in, its --name label, its agent, the Claude " +
			"config folder its transcript is in, the start of its session id, its last activity, " +
			"its state and the command that resumes it. The state is running when the process " +
			"hrk main --exec started for that agent still runs, lost when an hrk hook holds the " +
			"lease of a Claude main although no such process runs, as after herdr restored its " +
			"pane without the launch environment (exit it and run its resume command), and " +
			"registered otherwise. A folder marked (inferred) was read back from the transcript " +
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
			mains := newestMains(sessions)
			if !all {
				owner, _ := runner.MainOwner(s, os.Getenv)
				mains = repositoryMains(s, mains, task.OwnerRoot(cmp.Or(owner, folderOwner(cmd))))
			}
			if len(mains) == 0 {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "no main session is registered here; hrk main list --all lists every one")
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "FOLDER\tLABEL\tAGENT\tCONFIG\tSESSION\tACTIVE\tSTATE\tRESUME")
			for _, m := range mains {
				folder, exact := mainFolder(m)
				shown := folder
				if !exact {
					shown += " (inferred)"
				}
				_, label := task.SplitOwner(m.Owner)
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", shown, label, cmp.Or(string(m.Harness), "claude"), mainConfigShown(m),
					m.ID[:min(8, len(m.ID))], mainActivity(m), mainState(s, m), mainResumeCommand(m, folder))
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "list the mains of every owner")
	return cmd
}

// newestMains keeps the newest session of each main, a harness and owner.
// Claude's records are the legacy ones, without a harness, newest last; one
// without an owner stands alone. A Claude session without a transcript yet,
// a launch before its first turn, never hides one that has a transcript.
func newestMains(sessions []state.MainSession) []state.MainSession {
	var out []state.MainSession
	for _, m := range sessions {
		i := slices.IndexFunc(out, func(o state.MainSession) bool {
			return o.Harness == m.Harness && o.Owner == m.Owner && m.Owner != ""
		})
		switch {
		case i < 0:
			out = append(out, m)
		case m.Harness == "" && (m.Transcript != "" || out[i].Transcript == ""),
			m.Harness != "" && m.UpdatedAt.After(out[i].UpdatedAt):
			out[i] = m
		}
	}
	return out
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

// mainState is running, lost or registered, as far as the state folder
// tells, without taking any lock: a running main's process is recorded and
// alive; a lost one is served by an auto re-arm hook, a live hrk process that
// holds its lease, while no recorded process runs, as a Claude restored
// without its launch environment.
func mainState(s *state.Store, m state.MainSession) string {
	if m.Owner == "" {
		return "registered"
	}
	if pid, err := runningMain(s, m.Owner, task.Harness(cmp.Or(string(m.Harness), "claude"))); err != nil {
		return "unknown"
	} else if pid != 0 {
		return "running"
	}
	if harness.MainUsesExtension(m.Harness) {
		return "registered"
	}
	held, known := s.CursorHeld(leaseName(m.Owner))
	if holder, pid := s.CursorHolder(leaseName(m.Owner)); (held || !known) && holder == autoarmHolder && hrkProcess(pid) {
		return "lost"
	}
	return "registered"
}

// hrkProcess reports whether pid runs this kit's binary, so a PID that a
// hook left in its lock file and another program reused does not count.
func hrkProcess(pid int) bool {
	if start, err := wait.ProcessStart(pid); pid <= 0 || err != nil || start == "" {
		return false
	}
	own, err := ownBinary()
	if err != nil {
		return false
	}
	if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil {
		return strings.TrimSuffix(exe, " (deleted)") == own
	}
	out, err := exec.Command("ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && filepath.Base(strings.TrimSpace(string(out))) == filepath.Base(own)
}

// mainResumeCommand is the command that resumes the main from folder.
func mainResumeCommand(m state.MainSession, folder string) string {
	agent := ""
	if harness.MainUsesExtension(m.Harness) {
		agent = " --agent " + string(m.Harness)
	}
	return "cd " + harness.ShellQuote(folder) + " && hrk main" + agent + " --exec --resume " + harness.ShellQuote(m.ID)
}
