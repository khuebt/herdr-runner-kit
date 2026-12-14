package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/redact"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// proc is one row of the process table. Start is the start time as ps
// prints it, which tells a process from a later one that reused its pid.
type proc struct {
	PID, PPID int
	Start     string
	Command   string
}

// MainSessionIDEnv is the Claude session ID selected by hrk main.
const MainSessionIDEnv = "HRK_MAIN_SESSION_ID"

// launchSession reports whether sessionID is the session hrk main selected at
// launch, or one that a /clear of it started and the main's SessionStart
// hook linked to it. s may be nil, which accepts only the launch session.
func launchSession(getenv func(string) string, sessionID string, s *state.Store) bool {
	expected := getenv(MainSessionIDEnv)
	return expected == "" || sessionID == expected || (s != nil && s.MainSessionParkedFrom(sessionID) == expected)
}

// MainProcessPID verifies the launch process and any session ID selected at
// launch. A restored Claude main can instead be recognized by its recorded ID.
func MainProcessPID(getenv func(string) string, sessionID string, s *state.Store) int {
	if !launchSession(getenv, sessionID, s) {
		return 0
	}
	pid, err := strconv.Atoi(getenv("HRK_MAIN"))
	if err != nil || pid <= 1 {
		return 0
	}
	if pid == os.Getpid() || pid == os.Getppid() {
		return pid
	}
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=").Output()
	if err == nil && hasAncestor(string(out), os.Getpid(), pid) {
		return pid
	}
	return 0
}

// CanUseRecordedMain permits an already recorded Claude ID to survive a
// missing launch environment or the disappearance of its old launch process.
func CanUseRecordedMain(getenv func(string) string, sessionID string, s *state.Store) bool {
	if !launchSession(getenv, sessionID, s) {
		return false
	}
	marker := getenv("HRK_MAIN")
	if marker == "" {
		return true
	}
	pid, err := strconv.Atoi(marker)
	return err == nil && pid > 1 && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

func hasAncestor(table string, pid, ancestor int) bool {
	parents := make(map[int]int)
	for line := range strings.SplitSeq(table, "\n") {
		if fields := strings.Fields(line); len(fields) == 2 {
			p, err := strconv.Atoi(fields[0])
			pp, parentErr := strconv.Atoi(fields[1])
			if err == nil && parentErr == nil {
				parents[p] = pp
			}
		}
	}
	for range len(parents) {
		pid = parents[pid]
		if pid <= 1 {
			return false
		}
		if pid == ancestor {
			return true
		}
	}
	return false
}

// survivorWait bounds how long a close waits for the runner's processes to
// exit after its agent quit, and survivorPoll is how often it looks.
const (
	survivorWait = 3 * time.Second
	survivorPoll = 500 * time.Millisecond
)

// maxNamedSurvivors is how many leftover processes a news line names; the
// rest are counted.
const maxNamedSurvivors = 3

// psTable lists every process with its parent, start time and command. The
// C locale keeps the start time in one format on Linux and macOS.
func psTable(ctx context.Context) ([]proc, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,lstart=,command=")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return parsePS(string(out))
}

// parsePS reads `ps -o pid=,ppid=,lstart=,command=` output. lstart is five
// words, such as "Thu Oct 15 01:21:00 2026".
func parsePS(out string) ([]proc, error) {
	var procs []proc
	for line := range strings.SplitSeq(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		words, rest := cutWords(line, 7)
		if len(words) < 7 {
			return nil, fmt.Errorf("ps: unexpected line %q", line)
		}
		pid, err1 := strconv.Atoi(words[0])
		ppid, err2 := strconv.Atoi(words[1])
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("ps: unexpected line %q", line)
		}
		procs = append(procs, proc{PID: pid, PPID: ppid, Start: strings.Join(words[2:7], " "), Command: strings.TrimSpace(rest)})
	}
	return procs, nil
}

// cutWords splits off the first n space-separated words of s and returns
// them with the rest of s as is.
func cutWords(s string, n int) ([]string, string) {
	var words []string
	for len(words) < n {
		s = strings.TrimLeft(s, " \t")
		if s == "" {
			break
		}
		i := strings.IndexAny(s, " \t")
		if i < 0 {
			words, s = append(words, s), ""
			break
		}
		words, s = append(words, s[:i]), s[i:]
	}
	return words, s
}

// descendants returns every process below root in the table, without root.
func descendants(table []proc, root int) []proc {
	children := map[int][]proc{}
	for _, p := range table {
		if p.PID != p.PPID {
			children[p.PPID] = append(children[p.PPID], p)
		}
	}
	var out []proc
	queue := []int{root}
	seen := map[int]bool{root: true}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		for _, c := range children[pid] {
			if !seen[c.PID] {
				seen[c.PID] = true
				out = append(out, c)
				queue = append(queue, c.PID)
			}
		}
	}
	return out
}

// survivors returns the processes of before that still run in table: same
// pid and same start time, so a reused pid is not mistaken for one.
func survivors(before, table []proc) []proc {
	now := make(map[int]string, len(table))
	for _, p := range table {
		now[p.PID] = p.Start
	}
	var out []proc
	for _, p := range before {
		if start, ok := now[p.PID]; ok && start == p.Start {
			out = append(out, p)
		}
	}
	return out
}

// snapshotProcs records the processes the runner's pane started, before its
// agent quits: once the agent exits, its children lose their parent and can
// no longer be traced to the runner through the tree, only through the
// runner environment they inherited, or the memory scopes they run in. The
// scopes still name them when herdr lost the pane, as after its restart. ok
// is false when there is nothing to check later, and a failure is recorded
// as process-check-skipped.
func (r *Runner) snapshotProcs(ctx context.Context, t *task.Task) ([]proc, bool) {
	if r.ProcTable == nil {
		return nil, false
	}
	info, paneErr := r.Herdr.PaneProcessInfo(ctx, t.Herdr.PaneID)
	if paneErr == nil && info.ShellPID <= 0 {
		paneErr = fmt.Errorf("herdr named no shell for %s", t.Herdr.PaneID)
	}
	if paneErr != nil && len(t.Scopes) == 0 {
		r.emit(t, "process-check-skipped", "could not list the runner's processes: "+firstLine(paneErr.Error(), 160), "")
		return nil, false
	}
	table, err := r.ProcTable(ctx)
	if err != nil {
		r.emit(t, "process-check-skipped", "could not list the runner's processes: "+firstLine(err.Error(), 160), "")
		return nil, false
	}
	scoped := slices.DeleteFunc(scopedProcs(table, t.Scopes), r.kitOwn)
	if paneErr != nil {
		return scoped, true
	}
	procs := append(descendants(table, info.ShellPID), r.markedProcs(table, t, info.ShellPID)...)
	for _, p := range scoped {
		if !slices.ContainsFunc(procs, func(q proc) bool { return q.PID == p.PID }) {
			procs = append(procs, p)
		}
	}
	return procs, true
}

// procEnviron reads a process's environment where the system shows it, in
// /proc on Linux.
func procEnviron(pid int) ([]byte, error) {
	return os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
}

// markedProcs returns the processes outside the pane shell's tree that carry
// t's runner environment: a command the agent started with & in a shell that
// exited at once, as Claude's Bash tool does, is re-parented to init or a
// subreaper long before the close. The shell, its tree, this process and
// the kit's own commands, such as a report's detached follow-up, are left
// out.
func (r *Runner) markedProcs(table []proc, t *task.Task, shell int) []proc {
	if r.ProcEnv == nil {
		return nil
	}
	inTree := map[int]bool{shell: true, os.Getpid(): true}
	for _, p := range descendants(table, shell) {
		inTree[p.PID] = true
	}
	marks := [][]byte{[]byte("HRK_TASK=" + t.ID), []byte("HRK_STATE_DIR=" + r.Store.Dir())}
	var out []proc
	for _, p := range table {
		if inTree[p.PID] || r.kitOwn(p) {
			continue
		}
		env, err := r.ProcEnv(p.PID)
		if err != nil {
			continue
		}
		if hasEnv(env, marks) {
			out = append(out, p)
		}
	}
	return out
}

// kitOwn reports whether p is this process or one of the kit's own commands,
// such as a handoff's detached launcher or a report's follow-up, under
// either name: runners started before the rename call it as
// herdr-runner-kit. Neither is ever a process the runner left behind.
func (r *Runner) kitOwn(p proc) bool {
	if p.PID == os.Getpid() {
		return true
	}
	switch filepath.Base(strings.Fields(p.Command + " x")[0]) {
	case filepath.Base(r.Bin), "hrk", "herdr-runner-kit":
		return true
	}
	return false
}

// hasEnv reports whether a NUL-separated environment holds every one of
// entries exactly.
func hasEnv(env []byte, entries [][]byte) bool {
	for _, want := range entries {
		found := false
		for e := range bytes.SplitSeq(env, []byte{0}) {
			if bytes.Equal(e, want) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// reportSurvivors waits briefly for the processes of before to exit, then
// names the ones still running in one processes-left event. It never
// signals them: they may be a dev server the user still wants.
func (r *Runner) reportSurvivors(ctx context.Context, t *task.Task, before []proc) {
	if left := r.waitSurvivors(ctx, t, before); len(left) > 0 {
		r.emit(t, "processes-left", survivorSummary(left, "after its tab closed"), "")
	}
}

// scopeLeft returns the processes still running in t's memory scopes. Those
// outlive a herdr restart or an OOM kill of herdr: the scopes are not part
// of herdr's service. A runner that is lost has them listed before it fails:
// a wait that reports the failure may exit, and end this process with it, as
// soon as the failure is written.
func (r *Runner) scopeLeft(ctx context.Context, t *task.Task) ([]proc, error) {
	if r.ProcTable == nil || len(t.Scopes) == 0 {
		return nil, nil
	}
	table, err := r.ProcTable(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(scopedProcs(table, t.Scopes), r.kitOwn), nil
}

// reportScopeLeft names the processes scopeLeft found once t's runner was
// lost. It never signals them.
func (r *Runner) reportScopeLeft(t *task.Task, left []proc, psErr error) {
	switch {
	case psErr != nil:
		r.emit(t, "process-check-skipped", "could not list the runner's processes: "+firstLine(psErr.Error(), 160), "")
	case len(left) > 0:
		r.emit(t, "processes-left", survivorSummary(left, "after its runner was lost"), "")
	}
}

// waitSurvivors waits briefly for the processes of before to exit and
// returns the ones still running. A process table that cannot be read is
// recorded as process-check-skipped and returns none.
func (r *Runner) waitSurvivors(ctx context.Context, t *task.Task, before []proc) []proc {
	if len(before) == 0 {
		return nil
	}
	for waited := time.Duration(0); ; waited += survivorPoll {
		table, err := r.ProcTable(ctx)
		if err != nil {
			r.emit(t, "process-check-skipped", "could not list the runner's processes: "+firstLine(err.Error(), 160), "")
			return nil
		}
		if left := survivors(before, table); len(left) == 0 || waited >= survivorWait {
			return left
		}
		r.Sleep(survivorPoll)
	}
}

// survivorSummary names up to maxNamedSurvivors leftover processes, with
// their commands redacted, and counts the rest. when says after what they
// still run.
func survivorSummary(left []proc, when string) string {
	noun := "processes"
	if len(left) == 1 {
		noun = "process"
	}
	return fmt.Sprintf("%d %s the runner started still run %s: %s (stop them yourself if not needed)", len(left), noun, when, procList(left))
}

// procList names up to maxNamedSurvivors processes by pid and redacted
// command, and counts the rest.
func procList(procs []proc) string {
	named := make([]string, 0, maxNamedSurvivors)
	for _, p := range procs[:min(len(procs), maxNamedSurvivors)] {
		named = append(named, fmt.Sprintf("%d `%s`", p.PID, firstLine(redact.Secrets(p.Command), 60)))
	}
	list := strings.Join(named, ", ")
	if extra := len(procs) - len(named); extra > 0 {
		list += fmt.Sprintf(" and %d more", extra)
	}
	return list
}

// carriedNote tells the next session of a relaunched runner which
// processes of the previous one still run.
func carriedNote(left []proc) string {
	return "Still running from the previous session: " + procList(left) + ". Stop them or reuse them; do not start duplicates."
}
