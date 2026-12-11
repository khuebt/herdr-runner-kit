package project

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// AsBuiltSection is one "## " section of the as-built description with
// the evidence files its statements cite.
type AsBuiltSection struct {
	Title    string
	Evidence []string
}

// AsBuilt is the as-built description: the commit it was checked against
// and its sections.
type AsBuilt struct {
	BuiltOn  string
	Sections []AsBuiltSection
}

var (
	// evidenceMark opens the evidence of a statement.
	evidenceMark = regexp.MustCompile(`(?i)\bevidence:`)
	codeSpan     = regexp.MustCompile("`([^`\n]+)`")
	// lineSuffix is a line or line range after an evidence path:
	// :42, :42-50, #L42 or #L42-L50.
	lineSuffix = regexp.MustCompile(`(:[0-9]+(-[0-9]+)?|#L[0-9]+(-L?[0-9]+)?)$`)
	commitSHA  = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
)

// ParseAsBuilt reads an as-built description: built-on in its front
// matter, a commit sha, then per "## " section the repository paths in
// backticks after "Evidence:" on each line. A path loses a line suffix
// such as :42 or #L42; a commit sha, a path outside the repository and
// anything that is not a plain relative path is not an evidence file.
func ParseAsBuilt(data []byte) (AsBuilt, error) {
	front, body, err := splitFrontMatter(data)
	if err != nil {
		return AsBuilt{}, fmt.Errorf("%s %w", AsBuiltPath, err)
	}
	var meta struct {
		BuiltOn string `yaml:"built-on"`
	}
	if err := yaml.Unmarshal(front, &meta); err != nil {
		return AsBuilt{}, fmt.Errorf("%s: %w", AsBuiltPath, err)
	}
	var doc AsBuilt
	doc.BuiltOn = strings.TrimSpace(meta.BuiltOn)
	if !commitSHA.MatchString(doc.BuiltOn) {
		return AsBuilt{}, fmt.Errorf("%s has no built-on commit in its front matter: want the sha of the commit it was checked against, such as built-on: 1a2b3c4d", AsBuiltPath)
	}
	sec := -1
	fence := false
	sc := bufio.NewScanner(bytes.NewReader(body))
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "```"):
			fence = !fence
			continue
		case fence:
			continue
		case strings.HasPrefix(trimmed, "## "):
			doc.Sections = append(doc.Sections, AsBuiltSection{Title: strings.TrimSpace(trimmed[3:])})
			sec = len(doc.Sections) - 1
			continue
		case sec < 0:
			continue
		}
		loc := evidenceMark.FindStringIndex(line)
		if loc == nil {
			continue
		}
		for _, m := range codeSpan.FindAllStringSubmatch(line[loc[1]:], -1) {
			if p, ok := evidencePath(m[1]); ok && !slices.Contains(doc.Sections[sec].Evidence, p) {
				doc.Sections[sec].Evidence = append(doc.Sections[sec].Evidence, p)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return AsBuilt{}, fmt.Errorf("read %s: %w", AsBuiltPath, err)
	}
	return doc, nil
}

// evidencePath is the repository path a code span of evidence names, and
// whether it names one: a plain relative path, without its line suffix,
// that stays inside the repository and is no commit sha.
func evidencePath(span string) (string, bool) {
	p := lineSuffix.ReplaceAllString(strings.TrimSpace(span), "")
	p = strings.TrimSuffix(strings.TrimPrefix(p, "./"), "/")
	switch {
	case p == "" || commitSHA.MatchString(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "-") || strings.HasPrefix(p, ":"):
		return "", false
	case strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f || r == ' ' || r == '\\' }):
		return "", false
	case path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../"):
		return "", false
	}
	return p, true
}

// StaleSection is a section of the as-built description whose evidence
// changed since built-on: each changed file with the commits since that
// touched it, newest first, and each file that neither built-on nor HEAD
// holds.
type StaleSection struct {
	Title   string
	Changed map[string][]string
	Missing []string
}

// Staleness is the as-built description of a repository held against its
// history.
type Staleness struct {
	// Found is false when HEAD holds no as-built description.
	Found   bool
	BuiltOn string
	// Stale lists the sections whose evidence changed, Current those whose
	// evidence did not and Unchecked those that cite no evidence file, in
	// the order of the description.
	Stale     []StaleSection
	Current   []string
	Unchecked []string
	// Files counts the evidence files checked.
	Files int
}

// maxStaleCommits bounds the commits named per changed evidence file.
const maxStaleCommits = 3

// CheckAsBuilt holds the as-built description committed at HEAD of root
// against git: an evidence file whose content at HEAD differs from its
// content at built-on, or that neither holds, makes its section stale.
// Content counts rather than the commits between, so a change that was
// squashed into the base branch with the description stays current. The
// commits since built-on that touched a changed file are named. A
// built-on this repository does not hold is an error.
func CheckAsBuilt(ctx context.Context, root string) (Staleness, error) {
	data, ok, err := committedFile(ctx, root, AsBuiltPath)
	if err != nil || !ok {
		return Staleness{}, err
	}
	doc, err := ParseAsBuilt(data)
	if err != nil {
		return Staleness{}, err
	}
	st := Staleness{Found: true, BuiltOn: doc.BuiltOn}
	if _, err := git(ctx, root, "rev-parse", "--verify", "-q", doc.BuiltOn+"^{commit}"); err != nil {
		return st, fmt.Errorf("built-on %s of %s is no commit of %s; fetch it, or check the description again and set built-on to the commit at HEAD", doc.BuiltOn, AsBuiltPath, root)
	}
	var files []string
	for _, s := range doc.Sections {
		for _, f := range s.Evidence {
			if !slices.Contains(files, f) {
				files = append(files, f)
			}
		}
	}
	st.Files = len(files)
	if len(files) == 0 {
		for _, s := range doc.Sections {
			st.Unchecked = append(st.Unchecked, s.Title)
		}
		return st, nil
	}
	specs := literalPaths(files)
	touched, err := gitNames(ctx, root, append([]string{"diff", "--name-only", "-z", "--no-renames", doc.BuiltOn, "HEAD", "--"}, specs...))
	if err != nil {
		return st, fmt.Errorf("compare the evidence of %s: %w", AsBuiltPath, err)
	}
	var held []string
	for _, rev := range []string{doc.BuiltOn, "HEAD"} {
		names, err := gitNames(ctx, root, append([]string{"ls-tree", "-r", "-z", "--name-only", rev, "--"}, specs...))
		if err != nil {
			return st, fmt.Errorf("list the evidence of %s: %w", AsBuiltPath, err)
		}
		held = append(held, names...)
	}
	commits := map[string][]string{}
	for _, s := range doc.Sections {
		if len(s.Evidence) == 0 {
			st.Unchecked = append(st.Unchecked, s.Title)
			continue
		}
		stale := StaleSection{Title: s.Title, Changed: map[string][]string{}}
		for _, f := range s.Evidence {
			switch {
			case !holds(held, f):
				stale.Missing = append(stale.Missing, f)
				continue
			case !holds(touched, f):
				continue
			}
			if _, done := commits[f]; !done {
				out, err := git(ctx, root, "log", "--format=%h", fmt.Sprintf("-n%d", maxStaleCommits), doc.BuiltOn+"..HEAD", "--", ":(literal)"+f)
				if err != nil {
					return st, fmt.Errorf("read the history of %s: %w", f, err)
				}
				commits[f] = strings.Fields(out)
			}
			stale.Changed[f] = commits[f]
		}
		if len(stale.Changed)+len(stale.Missing) > 0 {
			st.Stale = append(st.Stale, stale)
		} else {
			st.Current = append(st.Current, s.Title)
		}
	}
	return st, nil
}

// literalPaths makes paths git pathspecs that match each path literally,
// so no character in one acts as a glob or pathspec magic.
func literalPaths(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = ":(literal)" + p
	}
	return out
}

// gitNames runs git with args in root and splits its NUL-separated
// output into names.
func gitNames(ctx context.Context, root string, args []string) ([]string, error) {
	out, err := git(ctx, root, args...)
	if err != nil {
		return nil, err
	}
	var names []string
	for n := range strings.SplitSeq(out, "\x00") {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	return names, nil
}

// holds reports whether names holds file f, or a file in folder f.
func holds(names []string, f string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return n == f || strings.HasPrefix(n, f+"/") })
}

// Lines describes each stale section on one line: its title, each changed
// file with the commits that changed it, and each file gone.
func (st Staleness) Lines() []string {
	lines := make([]string, 0, len(st.Stale))
	for _, s := range st.Stale {
		var parts []string
		for _, f := range slices.Sorted(maps.Keys(s.Changed)) {
			part := f + " changed"
			if c := s.Changed[f]; len(c) > 0 {
				part += " in " + strings.Join(c, ", ")
			}
			parts = append(parts, part)
		}
		for _, f := range s.Missing {
			parts = append(parts, f+" is in neither built-on nor HEAD")
		}
		lines = append(lines, fmt.Sprintf("## %s: %s", s.Title, strings.Join(parts, "; ")))
	}
	return lines
}

// StaleTitles lists the titles of the stale sections.
func (st Staleness) StaleTitles() []string {
	out := make([]string, len(st.Stale))
	for i, s := range st.Stale {
		out[i] = s.Title
	}
	return out
}
