package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// AuditCheck is one of the repository's own checks the adoption audit
// ran and found safe and quick: it needs no secret, database, network
// service or deploy target, installs nothing and writes no tracked file.
// adopt finish runs each again at HEAD and, when it fails there, at the
// base, so an adoption that breaks one does not go live.
type AuditCheck struct {
	Command string `yaml:"command"`
	// Result is what the audit found: pass, fail or could-not-run.
	Result string `yaml:"result"`
}

// The results an audit gives a check.
var checkResults = []string{"pass", "fail", "could-not-run"}

// maxAuditChecks bounds the checks finish runs.
const maxAuditChecks = 10

// CheckTimeout bounds one run of a repository check at finish.
var CheckTimeout = 10 * time.Minute

// ParseAuditChecks reads the checks of a gaps file: the optional
// top-level key checks beside gaps. A check that is not one plain line,
// or looks like it holds a secret, is refused.
func ParseAuditChecks(data []byte) ([]AuditCheck, error) {
	var file struct {
		Checks []AuditCheck `yaml:"checks"`
	}
	if err := yaml.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("parse the checks of the gaps file: %w", err)
	}
	if len(file.Checks) > maxAuditChecks {
		return nil, fmt.Errorf("the gaps file lists %d checks, more than %d; keep the quick ones", len(file.Checks), maxAuditChecks)
	}
	for i, c := range file.Checks {
		c.Command, c.Result = strings.TrimSpace(c.Command), strings.TrimSpace(c.Result)
		switch {
		case c.Command == "":
			return nil, fmt.Errorf("check %d has no command", i+1)
		case hasControl(c.Command) || strings.Contains(c.Command, "\n"):
			return nil, fmt.Errorf("check %d is not one plain line", i+1)
		case len([]rune(c.Command)) > 200:
			return nil, fmt.Errorf("check %d is longer than 200 characters", i+1)
		case hasSecret(c.Command):
			return nil, fmt.Errorf("check %d looks like it holds a secret", i+1)
		case !slices.Contains(checkResults, c.Result):
			return nil, fmt.Errorf("check %d result %q: want %s", i+1, clip(c.Result, 20), strings.Join(checkResults, ", "))
		}
		file.Checks[i] = c
	}
	return file.Checks, nil
}

// auditChecks reads the checks of the gaps file rec's latest imported
// audit wrote, nil when its out folder holds none any more.
func auditChecks(s *state.Store, rec Record) ([]AuditCheck, error) {
	if rec.Adoption == nil || rec.Adoption.AuditTask == "" {
		return nil, nil
	}
	t, err := s.Get(rec.Adoption.AuditTask)
	if err != nil {
		return nil, nil // the task is gone: nothing to compare
	}
	for _, p := range auditGapsFiles(s, t) {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		return ParseAuditChecks(data)
	}
	return nil, nil
}

// auditGapsFiles are where audit task t's gaps file may be: the one its
// report named, then its out folder's.
func auditGapsFiles(s *state.Store, t *task.Task) []string {
	var out []string
	if p := AuditGapsPath(t); p != "" {
		out = append(out, p)
	}
	return append(out, s.TaskDir(t.ID)+"/out/"+GapsFile)
}

// CheckRun is a repository check run at HEAD and, when it failed there,
// at the base.
type CheckRun struct {
	Command string
	// Head is whether it passed at HEAD; Base whether it passed at the
	// base, set only when it failed at HEAD and the base was checked.
	Head, Base, BaseRan bool
	// Output is the end of what it printed at HEAD when it failed.
	Output string
}

// New reports whether the adoption broke the check: it passes at the
// base and fails at HEAD.
func (c CheckRun) New() bool { return !c.Head && c.BaseRan && c.Base }

// compareChecks runs each check in root at HEAD, and each that fails
// there again at base in a temporary worktree, which it removes.
func compareChecks(ctx context.Context, root, base string, checks []AuditCheck) ([]CheckRun, error) {
	var runs []CheckRun
	var tree string
	defer func() {
		if tree != "" {
			_, _ = git(context.WithoutCancel(ctx), root, "worktree", "remove", "--force", tree)
			_ = os.RemoveAll(tree)
		}
	}()
	for _, c := range checks {
		r := CheckRun{Command: c.Command}
		r.Head, r.Output = runCheck(ctx, root, c.Command)
		if !r.Head && base != "" {
			if tree == "" {
				dir, err := os.MkdirTemp("", "adopt-base-")
				if err != nil {
					return runs, err
				}
				tree = dir
				if _, err := git(ctx, root, "worktree", "add", "--detach", "--quiet", tree, base); err != nil {
					return runs, fmt.Errorf("check out the base %s to compare the checks: %w", shortSHA(base), err)
				}
			}
			r.Base, _ = runCheck(ctx, tree, c.Command)
			r.BaseRan = true
		}
		runs = append(runs, r)
	}
	return runs, nil
}

// runCheck runs command with sh in dir, bounded by CheckTimeout, and
// reports whether it passed and, when it did not, the end of its output.
func runCheck(ctx context.Context, dir, command string) (bool, string) {
	cctx, cancel := context.WithTimeout(ctx, CheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "sh", "-c", command)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if err == nil {
		return true, ""
	}
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		return false, fmt.Sprintf("timed out after %s", CheckTimeout)
	}
	return false, lastLines(out.String(), 5)
}

// lastLines is the last n lines of s on one line each, joined by " | ".
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	for i, l := range lines {
		lines[i] = clip(strings.TrimSpace(l), 160)
	}
	return strings.Join(lines, " | ")
}

// checksError refuses adopt finish when the adoption broke one of the
// repository's own checks: it passes at the base and fails at HEAD.
func checksError(runs []CheckRun, base, ref string) error {
	var broken []string
	for _, r := range runs {
		if r.New() {
			broken = append(broken, fmt.Sprintf("`%s` (%s)", r.Command, orDash(r.Output)))
		}
	}
	if len(broken) == 0 {
		return nil
	}
	return fmt.Errorf("the adoption broke the repository's own check(s), which pass at %s, the merge base with %s, and fail at HEAD: %s; fix them on this branch, such as by linking new handbook files where the repository's layout check wants them, then retry",
		shortSHA(base), ref, strings.Join(broken, "; "))
}

// PathMismatches lists the paths and globs the process values give that
// match no file at HEAD of root: each glob of review.paths, and the path
// of each files.* key, so a mistyped or invented path is caught before it
// steers a review or a runner. A target value is left out.
func PathMismatches(ctx context.Context, root string, values map[string]string) ([]string, error) {
	names, err := gitNames(ctx, root, []string{"ls-tree", "-r", "-z", "--name-only", "HEAD"})
	if err != nil {
		return nil, fmt.Errorf("list the files at HEAD: %w", err)
	}
	held := pathSet(names)
	matches := func(glob string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return matchGlob(glob, n) })
	}
	var out []string
	if v := strings.TrimSpace(values["review.paths"]); v != "" && !hasTarget(v) {
		for g := range strings.SplitSeq(v, ",") {
			if g = strings.Trim(strings.TrimSpace(g), "/"); g != "" && !matches(g) {
				out = append(out, fmt.Sprintf("review.paths glob %s matches no file at HEAD", g))
			}
		}
	}
	for _, it := range Checklist {
		v := strings.TrimSpace(values[it.Key])
		if it.Kind != KindFile || v == "" || hasTarget(v) {
			continue
		}
		if p, ok := evidencePath(v); ok && !held[p] {
			out = append(out, fmt.Sprintf("%s names %s, which HEAD does not hold", it.Key, p))
		}
	}
	return out, nil
}
