package project

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/khuebt/herdr-runner-kit/internal/redact"
)

// AuditCheck is one of the repository's own checks the adoption audit
// ran and found safe and quick: it needs no secret, database, network
// service or deploy target, installs nothing and writes no tracked file.
// adopt finish runs each again at HEAD and, when it fails there, at the
// base, so an adoption that breaks one does not go live.
type AuditCheck struct {
	Command string `json:"command" yaml:"command"`
	// Result is what the audit found: pass, fail or could-not-run.
	Result string `json:"result" yaml:"result"`
}

// CouldNotRun is the audit's result for a check it could not run, such as
// one that needs a database: finish never runs it.
const CouldNotRun = "could-not-run"

// The results an audit gives a check.
var checkResults = []string{"pass", "fail", CouldNotRun}

// maxAuditChecks bounds the checks finish runs.
const maxAuditChecks = 10

// CheckTimeout bounds one run of a repository check at finish, and
// ChecksBudget all of them together.
var (
	CheckTimeout = 5 * time.Minute
	ChecksBudget = 20 * time.Minute
)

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

// RunnableChecks are the checks of rec's adoption that finish runs: those
// the audit could run.
func RunnableChecks(rec Record) []AuditCheck {
	if rec.Adoption == nil {
		return nil
	}
	var out []AuditCheck
	for _, c := range rec.Adoption.Checks {
		if c.Result != CouldNotRun {
			out = append(out, c)
		}
	}
	return out
}

// CheckRun is a repository check run at HEAD and, when it failed there,
// at the base.
type CheckRun struct {
	Command string
	// Head is whether it passed at HEAD; Base whether it passed at the
	// base, set only when it failed at HEAD and the base was checked.
	Head, Base, BaseRan bool
	// Uncompared says why the base run proves nothing, such as a command
	// or module the base's fresh worktree lacks: "" when it does.
	Uncompared string
	// Output is the end of what it printed at HEAD when it failed, with
	// anything that looks like a secret hidden.
	Output string
}

// New reports whether the adoption broke the check: it passes at the
// base and fails at HEAD.
func (c CheckRun) New() bool { return !c.Head && c.BaseRan && c.Base }

// dependencyDirs are folders a check reads its installed dependencies
// from, which git ignores, so a fresh worktree of the base lacks them.
var dependencyDirs = []string{"node_modules", "vendor", ".venv", "venv", "bower_components", ".bundle"}

// envFailure is output that says a run failed for its environment, not
// for what the check tests.
var envFailure = regexp.MustCompile(`(?i)command not found|not found: |cannot find module|module_not_found|modulenotfounderror|no module named|missing (?:dependencies|packages)|node_modules|could not resolve|run (?:npm|pnpm|yarn) install`)

// compareChecks runs each check in root at HEAD, and each that fails
// there again at base in a temporary worktree, which it removes. Each run
// has CheckTimeout, and all of them ChecksBudget; progress goes to w.
func compareChecks(ctx context.Context, w io.Writer, root, base string, checks []AuditCheck) ([]CheckRun, error) {
	ctx, cancel := context.WithTimeout(ctx, ChecksBudget)
	defer cancel()
	var runs []CheckRun
	var tree string
	defer func() {
		if tree != "" {
			_, _ = git(context.WithoutCancel(ctx), root, "worktree", "remove", "--force", tree)
			_ = os.RemoveAll(tree)
		}
	}()
	// A dependency folder the checkout has and the base's worktree lacks
	// makes a failure at the base prove nothing.
	var deps []string
	for _, d := range dependencyDirs {
		if info, err := os.Stat(filepath.Join(root, d)); err == nil && info.IsDir() {
			deps = append(deps, d)
		}
	}
	for i, c := range checks {
		r := CheckRun{Command: c.Command}
		if ctx.Err() != nil {
			r.Uncompared = fmt.Sprintf("not run: the %s budget of the checks ran out", ChecksBudget)
			runs = append(runs, r)
			continue
		}
		fmt.Fprintf(w, "check %d/%d at HEAD: %s\n", i+1, len(checks), c.Command)
		r.Head, _, r.Output = runCheck(ctx, root, c.Command)
		if r.Head || base == "" {
			runs = append(runs, r)
			continue
		}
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
		fmt.Fprintf(w, "check %d/%d at the base %s: %s\n", i+1, len(checks), shortSHA(base), c.Command)
		var out string
		var code int
		r.Base, code, out = runCheck(ctx, tree, c.Command)
		r.BaseRan = true
		switch {
		case r.Base:
		case code == 127 || envFailure.MatchString(out):
			r.Uncompared = "at the base it failed for its environment: " + orDash(out)
		case len(deps) > 0:
			r.Uncompared = "the base's worktree lacks the checkout's " + strings.Join(deps, ", ")
		case code < 0:
			r.Uncompared = "at the base it " + out
		}
		runs = append(runs, r)
	}
	return runs, nil
}

// runCheck runs command with sh in dir in its own process group, bounded
// by CheckTimeout: the whole group is stopped when it runs out. It
// reports whether it passed, its exit code (-1 when it was stopped) and,
// when it failed, the end of its output with secrets hidden.
func runCheck(ctx context.Context, dir, command string) (bool, int, string) {
	cctx, cancel := context.WithTimeout(ctx, CheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "sh", "-c", command)
	cmd.Dir = dir
	out, err := combinedInGroup(cctx, cmd)
	if cmd.Process != nil {
		_ = signalGroup(cmd.Process.Pid, syscall.SIGKILL) // nothing it started outlives it
	}
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return true, 0, ""
	}
	if cctx.Err() != nil {
		return false, -1, fmt.Sprintf("was stopped after %s", CheckTimeout)
	}
	code := -1
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
		code = exit.ExitCode()
	}
	return false, code, redact.Secrets(lastLines(out, 5))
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
// repository's own checks, which passes at the base and fails at HEAD,
// or when a check that fails at HEAD could not be compared, unless skip
// is set.
func checksError(runs []CheckRun, base, ref string) error {
	var broken, uncompared []string
	for _, r := range runs {
		switch {
		case r.New():
			broken = append(broken, fmt.Sprintf("`%s` (%s)", r.Command, orDash(r.Output)))
		case r.Uncompared != "" && !r.Head:
			uncompared = append(uncompared, fmt.Sprintf("`%s` (%s)", r.Command, r.Uncompared))
		}
	}
	if len(broken) > 0 {
		return fmt.Errorf("the adoption broke the repository's own check(s), which pass at %s, the merge base with %s, and fail at HEAD: %s; fix them on this branch, such as by linking new handbook files where the repository's layout check wants them, then retry",
			shortSHA(base), ref, strings.Join(broken, "; "))
	}
	if len(uncompared) > 0 {
		return fmt.Errorf("the repository's own check(s) fail at HEAD and the kit could not compare them with %s, the merge base with %s: %s; fix them, or check them yourself and pass --skip-checks to go live without comparing them",
			shortSHA(base), ref, strings.Join(uncompared, "; "))
	}
	return nil
}

// PathMismatches lists the paths and globs the process values give that
// match no file at HEAD of root: each glob of review.paths, and the path
// of each files.* key, so a mistyped or invented path is caught before it
// steers a review or a runner. A target value is left out, and so is the
// key of a gap of rec decided move: the adoption put the file off, with a
// backlog item, so it is not in place yet. The folders for new packs and
// cards can start empty.
func PathMismatches(ctx context.Context, root string, values map[string]string, rec Record) ([]string, error) {
	layout, err := requestLayout(values)
	if err != nil {
		return nil, err
	}
	if values[RequestsKey] != "" {
		if err := checkRequestFolderAt(ctx, root, "HEAD", layout.Dir()); err != nil {
			return nil, err
		}
	}
	later := map[string]bool{}
	if rec.Adoption != nil {
		for _, g := range rec.Adoption.Gaps {
			if GapTarget(g) {
				later[g.Area] = true
			}
		}
	}
	names, err := gitNames(ctx, root, []string{"ls-tree", "-r", "-z", "--name-only", "HEAD"})
	if err != nil {
		return nil, fmt.Errorf("list the files at HEAD: %w", err)
	}
	held := pathSet(names)
	matches := func(glob string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return matchGlob(glob, n) })
	}
	var out []string
	if v := strings.TrimSpace(values["review.paths"]); v != "" && !hasTarget(v) && !later["review.paths"] {
		for g := range strings.SplitSeq(v, ",") {
			if g = strings.Trim(strings.TrimSpace(g), "/"); g != "" && !matches(g) {
				out = append(out, fmt.Sprintf("review.paths glob %s matches no file at HEAD", g))
			}
		}
	}
	for _, it := range Checklist {
		v := strings.TrimSpace(values[it.Key])
		if it.Kind != KindFile || v == "" || hasTarget(v) || later[it.Key] || it.Key == InitiativesKey || it.Key == RequestsKey {
			continue
		}
		if p, ok := evidencePath(v); ok && !held[p] {
			out = append(out, fmt.Sprintf("%s names %s, which HEAD does not hold", it.Key, p))
		}
	}
	return out, nil
}
