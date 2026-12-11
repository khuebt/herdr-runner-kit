package project

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// Text the kit commits into a project's repository is read by the project
// team, who need not know the kit, its runners or the owner's machine. It
// names no tool, no runner task id and no home path; those stay in terminal
// output, news and runner reports.
var neutralRules = []struct {
	what string
	re   *regexp.Regexp
}{
	{"names the tool", regexp.MustCompile(`(?i)\b(herdr-runner-kit|herdr|hrk)\b`)},
	{"names a runner task id", regexp.MustCompile(`(?i)\b(runners?|tasks?|reviews?|reviewers?|audits?)\s+#?t[0-9]+\b`)},
	{"holds a home path", regexp.MustCompile(`(^|[\s("'` + "`" + `=:,\[])(~/|/home/|/Users/)`)},
}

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

// NeutralScope is where the tool-neutral check looks: the handbook, which
// holds every file the kit writes and every file a stage runner writes.
// A repository's own docs elsewhere may name what they like.
const NeutralScope = "handbook"

// CheckNeutral lists the lines of the handbook committed at HEAD of root
// that name the tool, a runner task id or a home path. It is a warning:
// a project's own handbook text may have a reason to.
func CheckNeutral(ctx context.Context, root string) ([]NeutralFinding, error) {
	// git grep narrows the files; the rules above decide each line.
	cmd := exec.CommandContext(ctx, "git", "-C", root, "grep", "-I", "-n", "-i", "-E", "--full-name",
		"herdr|hrk|t[0-9]|~/|/home/|/Users/", "HEAD", "--", NeutralScope)
	out, err := cmd.Output()
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil, nil // no line matches, or there is no handbook
	} else if err != nil {
		return nil, fmt.Errorf("search %s for tool names: %w", NeutralScope, err)
	}
	var found []NeutralFinding
	for line := range strings.SplitSeq(string(out), "\n") {
		// HEAD:<path>:<line>:<text>
		rest, ok := strings.CutPrefix(line, "HEAD:")
		if !ok {
			continue
		}
		path, rest, _ := strings.Cut(rest, ":")
		num, text, _ := strings.Cut(rest, ":")
		if what := neutralWhat(text); what != "" {
			n, _ := strconv.Atoi(num)
			found = append(found, NeutralFinding{Path: path, Line: n, What: what})
		}
	}
	return found, nil
}

// warnNeutral warns on w about each added line of the changes staged in
// root under paths that is not tool-neutral, before the kit commits them.
func warnNeutral(ctx context.Context, w io.Writer, root string, paths []string) {
	diff, err := git(ctx, root, append([]string{"diff", "--cached", "-U0", "--no-color", "--no-ext-diff", "--"}, paths...)...)
	if err != nil {
		return
	}
	file, n := "", 0
	for line := range strings.SplitSeq(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "+++ "):
			file = strings.TrimPrefix(strings.TrimPrefix(line, "+++ "), "b/")
		case strings.HasPrefix(line, "@@ "):
			// @@ -a,b +c,d @@
			if f := strings.Fields(line); len(f) > 2 {
				n, _ = strconv.Atoi(strings.SplitN(strings.TrimPrefix(f[2], "+"), ",", 2)[0])
			}
		case strings.HasPrefix(line, "+"):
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
// task ids the kit's own record keeps, are rewritten when rendered.
var neutralDecisionRewrites = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`\s*\(hrk [^,()]*\)`), ""},
	{regexp.MustCompile(`\(hrk [^,()]*, `), "("},
	{regexp.MustCompile(`review t[0-9]+ queued for runner t[0-9]+ of`), "review queued for"},
	{regexp.MustCompile(` as t[0-9]+ on branch `), " on branch "},
	{regexp.MustCompile(`, reviewed by t[0-9]+`), ", with an independent review"},
	{regexp.MustCompile(`, again after t[0-9]+`), ", again"},
	{regexp.MustCompile(`(?i)\b(runners?|tasks?|reviews?|reviewers?|audits?)\s+#?t[0-9]+\b`), "$1"},
}

// neutralDecision is decision text as the committed records show it.
func neutralDecision(text string) string {
	for _, r := range neutralDecisionRewrites {
		text = r.re.ReplaceAllString(text, r.with)
	}
	return text
}

// neutralRecord is rec as the committed records show it: its decision
// lines tool-neutral. The kit's own record keeps them as recorded.
func neutralRecord(rec Record) Record {
	if len(rec.Decisions) == 0 {
		return rec
	}
	ds := make([]Decision, len(rec.Decisions))
	for i, d := range rec.Decisions {
		d.Text = neutralDecision(d.Text)
		ds[i] = d
	}
	rec.Decisions = ds
	return rec
}
