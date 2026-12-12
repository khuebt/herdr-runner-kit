package project

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Text the kit commits into a project's repository is read by the project
// team, who need not know the kit, its runners or the owner's machine. It
// names no tool, no runner task id and no home path; those stay in terminal
// output, news and runner reports.
//
// The rules aim at what the kit and its runners leave behind, and keep
// clear of a team's own words: a task id is the kit's lowercase t<digits>
// next to a word such as runner or task, or in parentheses, so "Task T1"
// of a team's plan is not one; a home path is ~/, /root/, C:\Users\ or
// /home/<user>/ (or /Users/<user>/) followed by a folder a home holds,
// so a web route such as /home/feed is not one.
var neutralRules = []struct {
	what string
	re   *regexp.Regexp
}{
	{"names the tool", regexp.MustCompile(`(?i)\b(herdr-runner-kit|herdr|hrk)\b`)},
	{"names a runner task id", regexp.MustCompile(`\b([Rr]unners?|[Tt]asks?|[Rr]eviews?|[Rr]eviewers?|[Aa]udits?)[\s-]+#?t[0-9]+\b|\(t[0-9]+\)`)},
	{homeWhat, regexp.MustCompile(`(^|[\s("'` + "`" + `=:,\[])(~/|/root/|[A-Za-z]:\\Users\\|/(home|Users)/[A-Za-z0-9._-]+/(\.[A-Za-z]|(` + homeFolders + `)\b))`)},
}

// homeWhat is the last rule's finding, which a line older than the
// adoption is spared: a team's runbook may name a path on its server.
const homeWhat = "holds a home path"

// homeFolders are the folders under a home that a path into it usually
// starts with.
const homeFolders = `Work|work|src|code|projects|repos|git|go|dev|Documents|Downloads|Desktop|bin|tmp`

// NeutralFinding is one line of committed text that is not tool-neutral.
type NeutralFinding struct {
	Path string
	Line int
	What string
}

func (f NeutralFinding) String() string {
	if f.Line > 0 {
		return fmt.Sprintf("%s:%d %s", f.Path, f.Line, f.What)
	}
	return fmt.Sprintf("%s %s", f.Path, f.What)
}

// neutralWhat says how text is not tool-neutral, "" when it is.
func neutralWhat(text string) string {
	var out []string
	for _, r := range neutralRules {
		if r.re.MatchString(text) {
			out = append(out, r.what)
		}
	}
	return strings.Join(out, ", ")
}

// NeutralFindings lists the lines of text, from the file at path, that are
// not tool-neutral.
func NeutralFindings(path, text string) []NeutralFinding {
	var out []NeutralFinding
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64*1024), max(len(text)+1, 64*1024))
	for n := 1; sc.Scan(); n++ {
		if what := neutralWhat(sc.Text()); what != "" {
			out = append(out, NeutralFinding{Path: path, Line: n, What: what})
		}
	}
	return out
}

// NeutralScope is the handbook, which the check scans along with any
// request cards configured outside it.
const NeutralScope = "handbook"

// CheckNeutral lists the lines of the handbook committed at HEAD of root
// that name the tool, a runner task id or a home path. It is a warning:
// a project's own handbook text may have a reason to. A line git blame
// gives to since, the commit an adoption started from, or to a commit
// before it, is not taken for a home path: it was the team's before the
// kit wrote anything, such as a server path in a runbook, even when the
// file moved since. since "" checks every line.
func CheckNeutral(ctx context.Context, root, since string) ([]NeutralFinding, error) {
	// A broken process standard cannot add a scope. The handbook can
	// still be checked independently.
	values, _ := CommittedProcess(ctx, root)
	layout, _ := requestLayout(values)
	paths := []string{NeutralScope}
	if !underDir(layout.Dir(), NeutralScope+"/") {
		paths = append(paths, ":(glob)"+layout.Dir()+"/*.md")
	}
	// git grep narrows the files; the rules above decide each line. -z
	// keeps a path that holds a colon or a non-ASCII letter as it is.
	cmd := exec.CommandContext(ctx, "git", append([]string{
		"-C", root, "grep", "-z", "-I", "-n", "-i", "-E", "--full-name",
		`herdr|hrk|t[0-9]|~/|/home/|/Users/|/root/|Users\\`, "HEAD", "--",
	}, paths...)...)
	out, err := cmd.Output()
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil, nil // no line matches, or there is no handbook
	} else if err != nil {
		return nil, fmt.Errorf("search %s for tool names: %w", NeutralScope, err)
	}
	var found []NeutralFinding
	for line := range strings.SplitSeq(string(out), "\n") {
		// HEAD:<path> NUL <line> NUL <text>
		f := strings.SplitN(line, "\x00", 3)
		if len(f) < 3 {
			continue
		}
		rel := strings.TrimPrefix(f[0], "HEAD:")
		if !underDir(rel, NeutralScope+"/") && !IsTicketKey(strings.TrimSuffix(path.Base(rel), ".md")) {
			continue
		}
		what := neutralWhat(f[2])
		if since != "" && strings.HasSuffix(what, homeWhat) && lineBefore(ctx, root, rel, f[1], since) {
			what = strings.TrimSuffix(strings.TrimSuffix(what, homeWhat), ", ")
		}
		if what != "" {
			n, _ := strconv.Atoi(f[1])
			found = append(found, NeutralFinding{Path: rel, Line: n, What: what})
		}
	}
	return found, nil
}

// warnNeutral warns on w about each added line of the changes staged in
// root under paths that is not tool-neutral, before the kit commits them.
func warnNeutral(ctx context.Context, w io.Writer, root string, paths []string) {
	diff, err := git(ctx, root, append([]string{
		"-c", "core.quotePath=false", "diff", "--cached", "-U0", "--no-color", "--no-ext-diff",
		"--src-prefix=a/", "--dst-prefix=b/", "--",
	}, paths...)...)
	if err != nil {
		return
	}
	// A file's header runs from its diff --git line to its first hunk; an
	// added line that starts with ++ inside a hunk is content.
	file, n, header := "", 0, false
	for line := range strings.SplitSeq(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			header = true
		case header && strings.HasPrefix(line, "+++ "):
			file = strings.TrimPrefix(strings.TrimPrefix(line, "+++ "), "b/")
		case strings.HasPrefix(line, "@@ "):
			header = false
			// @@ -a,b +c,d @@
			if f := strings.Fields(line); len(f) > 2 {
				n, _ = strconv.Atoi(strings.SplitN(strings.TrimPrefix(f[2], "+"), ",", 2)[0])
			}
		case !header && strings.HasPrefix(line, "+"):
			if what := neutralWhat(line[1:]); what != "" {
				fmt.Fprintf(w, "warning: %s, about to be committed; committed text should be tool-neutral\n", NeutralFinding{Path: file, Line: n, What: what})
			}
			n++
		}
	}
}

// warnNeutralValue warns on w when value, which the kit is about to copy
// into committed records as label, is not tool-neutral.
func warnNeutralValue(w io.Writer, label, value string) {
	if what := neutralWhat(value); what != "" {
		fmt.Fprintf(w, "warning: %s %s, and it is copied into the committed records; reword it without tool names, runner task ids or home paths\n", label, what)
	}
}

// Decision lines recorded before the records were tool-neutral, and the
// task ids the kit's own record keeps, are rewritten when rendered. Only
// the forms the kit itself wrote are matched, from the start of the line,
// so a user's note is left as written.
var neutralDecisionRewrites = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`^project created \(hrk new\)`), "project created"},
	{regexp.MustCompile(`^(adopted as a live project at [0-9a-f]+) \(hrk project adopt finish\)`), "$1"},
	{regexp.MustCompile(`^adopted the standard handbook layout \(hrk project handbook apply, ([0-9]+ file\(s\) changed)\)`), "adopted the standard handbook layout, $1"},
	{regexp.MustCompile(`^(request \S+: )review t[0-9]+ queued for runner t[0-9]+ of`), "${1}review queued for"},
	{regexp.MustCompile(`^(request \S+ (?:started|set ready and started) \([^)]*\)) as t[0-9]+ on branch `), "$1 on branch "},
	{regexp.MustCompile(`^(request \S+ runs phase \S+ of initiative \S+) as t[0-9]+ on branch `), "$1 on branch "},
	{regexp.MustCompile(`^(request \S+ .+? on branch \S+ from \S+), reviewed by t[0-9]+`), "$1, with an independent review"},
	{regexp.MustCompile(`^(request \S+ .+? on branch \S+ from \S+(?:, with an independent review)?), again after t[0-9]+`), "$1, again"},
}

// neutralDecision is decision text as the committed records show it.
func neutralDecision(text string) string {
	for _, r := range neutralDecisionRewrites {
		text = r.re.ReplaceAllString(text, r.with)
	}
	return text
}

// neutralRecord is rec as the committed records show it: its decision
// lines tool-neutral, and its adoption gaps without the audit's own text,
// which may name what the team does not use. The kit's own record keeps
// both as recorded.
func neutralRecord(rec Record) Record {
	ds := make([]Decision, len(rec.Decisions))
	for i, d := range rec.Decisions {
		d.Text = neutralDecision(d.Text)
		ds[i] = d
	}
	rec.Decisions = ds
	if rec.Adoption != nil {
		a := *rec.Adoption
		a.Gaps = make([]Gap, len(rec.Adoption.Gaps))
		for i, g := range rec.Adoption.Gaps {
			g.Documented, g.Actual, g.Evidence, g.Proposed = "", "", "", ""
			a.Gaps[i] = g
		}
		rec.Adoption = &a
	}
	return rec
}

// lineBefore reports whether git blame gives line n of path at HEAD of
// root to since or to a commit before it.
func lineBefore(ctx context.Context, root, path, n, since string) bool {
	out, err := git(ctx, root, "blame", "--porcelain", "-L", n+","+n, "HEAD", "--", path)
	if err != nil {
		return false
	}
	sha, _, _ := strings.Cut(out, " ")
	_, err = git(ctx, root, "merge-base", "--is-ancestor", sha, since)
	return err == nil
}

// AdoptionBase is the commit rec's adoption started from, "" for a
// project with no adoption: while it is under way, the merge base of HEAD
// with the base's remote ref. Once live, the adoption commit is that merge
// base, but earlier releases recorded HEAD of the adoption branch at
// finish, after the kit and its runners wrote the handbook: such a commit
// gives way to the point the branch left the base, its merge base with
// the base when it was squashed or is not merged, else the mainline commit
// before the merge that brought it in.
func AdoptionBase(ctx context.Context, root string, rec Record) string {
	if rec.Adoption == nil {
		return ""
	}
	values, _ := CommittedProcess(ctx, root)
	base := ReadBase(ctx, root, values)
	c := rec.Adoption.Commit
	switch {
	case c == "":
		return base.MergeBase(ctx, root)
	case base.Commit == "":
		return c
	}
	if mb, err := git(ctx, root, "merge-base", c, base.Commit); err == nil && mb != c {
		return mb
	}
	// c is in the base's history: the first mainline commit past it is
	// the merge that brought it in, unless c is on the mainline itself.
	out, err := git(ctx, root, "rev-list", "--first-parent", "--ancestry-path", "--reverse", c+".."+base.Commit)
	if err != nil || out == "" {
		return c
	}
	merge, _, _ := strings.Cut(out, "\n")
	if fork, err := git(ctx, root, "merge-base", merge+"^1", c); err == nil {
		return fork
	}
	return c
}
