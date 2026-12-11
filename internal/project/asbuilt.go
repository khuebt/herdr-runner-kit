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
	// Unread says, per line, what looked like evidence but names no
	// repository path, such as a command or a path without backticks.
	Unread []string
}

// AsBuilt is the as-built description: the commit it was checked against
// and its sections.
type AsBuilt struct {
	BuiltOn  string
	Sections []AsBuiltSection
}

// EvidenceWords are the words that open a statement's evidence, as
// "Evidence:" or "Evidence (path):", and name a table's evidence column,
// in the languages the handbook is written in.
var EvidenceWords = []string{"evidence", "bằng chứng", "chứng cứ"}

var (
	// evidenceMark opens the evidence of a statement.
	evidenceMark = regexp.MustCompile(`(?i)(?:^|[^\pL])(?:` + strings.Join(EvidenceWords, "|") + `)\s*(?:\([^)]*\))?\s*:`)
	// evidenceWord is a mention of evidence without its colon.
	evidenceWord = regexp.MustCompile(`(?i)(?:^|[^\pL])(?:` + strings.Join(EvidenceWords, "|") + `)(?:[^\pL]|$)`)
	// codeSpan is a code span: one or two backticks, so a path holding a
	// backtick can be cited as ``a`b.ts``.
	codeSpan = regexp.MustCompile("``\\s?([^\n]+?)\\s?``|`([^`\n]+)`")
	// lineSuffix is the lines an evidence path cites after it: :42,
	// :42-50 (or an en dash), :42:7, several of them comma-separated
	// such as :52,238,466 or :87-90,103-106, or #L42, #L42-L50 and #L42C7.
	lineSuffix = regexp.MustCompile(`(:L?[0-9]+([-–]L?[0-9]+)?(:[0-9]+)?(,\s*L?[0-9]+([-–]L?[0-9]+)?(:[0-9]+)?)*|#L[0-9]+(C[0-9]+)?([-–]L?[0-9]+(C[0-9]+)?)?(,\s*L?[0-9]+([-–]L?[0-9]+)?)*)$`)
	// lineNote is the lines a path cites written as words after it:
	// " (line 10)", " (lines 10-20)", " lines 10-20" or " L10".
	lineNote  = regexp.MustCompile(`\s+(\((?i:lines?|L)\s*[0-9][^)]*\)|(?i:lines?)\s+[0-9][0-9,\s–-]*|L[0-9]+([-–]L?[0-9]+)?)$`)
	commitSHA = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	// noEvidence is what a statement says when the repository shows none.
	noEvidence = regexp.MustCompile(`(?i)^[\s_*.:;,-]*(không rõ|unknown|none|n/a|-)?[\s_*.:;,-]*$`)
)

// isEvidenceHeader reports whether a table header cell names the
// evidence column: one of EvidenceWords, in any case, maybe with a note
// in parentheses such as "Evidence (path)".
func isEvidenceHeader(cell string) bool {
	c := strings.Trim(cell, "*_ :")
	if i := strings.Index(c, "("); i > 0 {
		c = strings.TrimSpace(c[:i])
	}
	return slices.ContainsFunc(EvidenceWords, func(w string) bool { return strings.EqualFold(c, w) })
}

// ParseAsBuilt reads an as-built description: built-on in its front
// matter, a commit sha, then per "## " section the repository paths in
// backticks that its statements cite as evidence: after "Evidence:" on a
// line, which may be a sub-line under its statement, or in the Evidence
// column of a table; EvidenceWords lists the words read as "Evidence". A
// path loses the lines it cites, such as :42, :52,238, #L42 or
// " (line 42)"; a commit sha, a path outside the repository and anything
// that is not a plain relative path is not an evidence file. A section's
// Unread lists, per line, the evidence it could not read as a path.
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
	// A table's first row names its columns; evCol is its Evidence column.
	inTable, evCol := false, -1
	var seen map[string]bool
	sc := bufio.NewScanner(bytes.NewReader(body))
	// A line holds as many evidence spans as it likes: the buffer takes
	// the whole body.
	sc.Buffer(make([]byte, 0, 64*1024), max(len(body)+1, 64*1024))
	// n counts the lines of the whole file: the front matter and its two
	// --- lines come first.
	n := bytes.Count(front, []byte("\n")) + 2
	for sc.Scan() {
		n++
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
			sec, seen = len(doc.Sections)-1, map[string]bool{}
			continue
		case sec < 0:
			continue
		}
		var cited string
		citing := false
		if loc := evidenceMark.FindStringIndex(line); loc != nil {
			cited, citing = line[loc[1]:], true
		} else if strings.HasPrefix(trimmed, "|") {
			cells := tableCells(trimmed)
			switch {
			case !inTable:
				inTable, evCol = true, slices.IndexFunc(cells, isEvidenceHeader)
			case evCol >= 0 && evCol < len(cells):
				cited, citing = cells[evCol], true
			}
		}
		if !strings.HasPrefix(trimmed, "|") {
			inTable, evCol = false, -1
		}
		unread := func(why string) {
			doc.Sections[sec].Unread = append(doc.Sections[sec].Unread, fmt.Sprintf("line %d: %s", n, why))
		}
		spans := codeSpan.FindAllStringSubmatch(cited, -1)
		switch {
		case citing && len(spans) == 0 && !noEvidence.MatchString(codeSpan.ReplaceAllString(cited, "")):
			unread("evidence with no path in backticks")
		case !citing && evidenceWord.MatchString(line) && codeSpan.MatchString(line) && !strings.HasPrefix(trimmed, "|"):
			unread("evidence with no colon after it, as Evidence: `path`")
		}
		for _, m := range spans {
			span := m[1] + m[2]
			p, ok := evidencePath(span)
			switch {
			case ok && !seen[p]:
				seen[p] = true
				doc.Sections[sec].Evidence = append(doc.Sections[sec].Evidence, p)
			case !ok && !commitSHA.MatchString(strings.TrimSpace(span)):
				unread(fmt.Sprintf("`%s` is no path in the repository", clip(oneLine(span), 80)))
			}
		}
	}
	if err := sc.Err(); err != nil {
		return AsBuilt{}, fmt.Errorf("read %s: %w", AsBuiltPath, err)
	}
	return doc, nil
}

// evidencePath is the repository path a code span of evidence names, and
// whether it names one: a plain relative path, without the lines it
// cites, that stays inside the repository, is no commit sha and is
// neither the repository root nor inside its .git folder, which git
// tracks no file of. A span with a space is a path only when it looks
// like one, its first word holding a folder and its last part a file name
// with no option, so a command such as `node scripts/build.js` or
// `go test ./...` is not read as a file.
func evidencePath(span string) (string, bool) {
	p := lineNote.ReplaceAllString(strings.TrimSpace(span), "")
	p = lineSuffix.ReplaceAllString(p, "")
	p = strings.TrimSuffix(strings.TrimPrefix(p, "./"), "/")
	switch {
	case p == "" || commitSHA.MatchString(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "-") || strings.HasPrefix(p, ":"):
		return "", false
	case strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '\\' }):
		return "", false
	case strings.Contains(p, " ") && !spacedPath(p):
		return "", false
	case path.Clean(p) != p || p == "." || p == ".." || strings.HasPrefix(p, "../"):
		return "", false
	case strings.EqualFold(strings.SplitN(p, "/", 2)[0], ".git"):
		return "", false
	}
	return p, true
}

// spacedPath reports whether p, which holds a space, looks like a file
// path rather than a command: its first word holds a folder, no word is
// an option, and its last part is a file name with an extension.
func spacedPath(p string) bool {
	first, _, _ := strings.Cut(p, " ")
	base := path.Base(p)
	return strings.Contains(first, "/") && !strings.Contains(p, " -") && !strings.HasPrefix(p, "~") &&
		strings.Contains(strings.TrimPrefix(base, "."), ".") && !strings.HasSuffix(base, ".")
}

// tableCells splits a markdown table row into its cells, at each pipe
// that is not escaped as \| and not inside a code span.
func tableCells(row string) []string {
	row = strings.TrimSpace(row)
	row = strings.TrimPrefix(row, "|")
	if strings.HasSuffix(row, "|") && !strings.HasSuffix(row, "\\|") {
		row = row[:len(row)-1]
	}
	var cells []string
	var cell strings.Builder
	code := false
	for i := 0; i < len(row); i++ {
		c := row[i]
		switch {
		case c == '\\' && i+1 < len(row) && row[i+1] == '|':
			cell.WriteByte('|')
			i++
			continue
		case c == '`':
			code = !code
		case c == '|' && !code:
			cells = append(cells, strings.TrimSpace(cell.String()))
			cell.Reset()
			continue
		}
		cell.WriteByte(c)
	}
	return append(cells, strings.TrimSpace(cell.String()))
}

// StaleSection is a section of the as-built description whose evidence
// changed since it was described: each changed file with the commits
// since that touched it, newest first.
type StaleSection struct {
	Title   string
	Changed map[string][]string
}

// MissingEvidence is a section of the as-built description that cites
// files the repository holds neither at HEAD nor where the description was
// last changed, such as a mistyped path or a name that is no file.
type MissingEvidence struct {
	Title string
	Files []string
}

// Staleness is the as-built description of a repository held against its
// history.
type Staleness struct {
	// Found is false when HEAD holds no as-built description.
	Found   bool
	BuiltOn string
	// Since is the commit that last changed the description at HEAD: its
	// evidence is compared between Since and HEAD.
	Since string
	// Warning says why built-on is not what the description should name,
	// a commit of the base branch's history; the check runs all the same.
	Warning string
	// Stale lists the sections whose evidence changed, Current those whose
	// evidence did not and Unchecked those that cite no evidence file, in
	// the order of the description. Missing lists the sections that cite
	// files the repository does not hold; such a section is not stale, and
	// is current only when it also cites files that did not change.
	Stale     []StaleSection
	Current   []string
	Unchecked []string
	Missing   []MissingEvidence
	// Unread lists the sections with evidence that names no repository
	// path, each with its lines and why, so a section is not left
	// unchecked without a word.
	Unread []AsBuiltSection
	// Files counts the evidence files checked; Cut names the sections
	// whose evidence files past MaxEvidenceFiles were left unchecked.
	Files int
	Cut   []string
	// Shared lists the sections where only a document other sections cite
	// too, such as a README, changed while their own evidence did not:
	// they count as current, with a note.
	Shared []StaleSection
	// Merged is set when every commit that made a section stale is in the
	// base branch already, as after pull requests merged without the
	// description's update.
	Merged bool
}

// maxStaleCommits bounds the commits named per changed evidence file.
const maxStaleCommits = 3

// MaxEvidenceFiles bounds the evidence files one check compares, so that a
// huge description neither slows every project status nor overflows the
// argument list of git.
const MaxEvidenceFiles = 2000

// CheckAsBuilt holds the as-built description committed at HEAD of root
// against git. The description describes the tree of the commit that last
// changed it, so an evidence file whose content at HEAD differs from its
// content there makes its section stale; the commits since that commit
// that touched a changed file are named. Since that commit carries the
// change it was written with, a description merged together with its
// change stays current however it is merged, squash included. built-on,
// the merge base with the base branch when it was written, must be a
// commit and an ancestor of HEAD; when it is not, as after a squash merge
// of a branch whose commit it named, Warning says so and the check runs
// all the same.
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
	for _, sec := range doc.Sections {
		if len(sec.Unread) > 0 {
			st.Unread = append(st.Unread, AsBuiltSection{Title: sec.Title, Unread: sec.Unread})
		}
	}
	if st.Since, err = git(ctx, root, "log", "-1", "--format=%H", "HEAD", "--", ":(literal)"+AsBuiltPath); err != nil || st.Since == "" {
		return st, fmt.Errorf("find the commit that last changed %s: %v", AsBuiltPath, err)
	}
	st.Warning = builtOnWarning(ctx, root, doc.BuiltOn, st.Since)
	var files []string
	seen := map[string]bool{}
	for _, s := range doc.Sections {
		cut := false
		for _, f := range s.Evidence {
			switch {
			case seen[f]:
			case len(files) >= MaxEvidenceFiles:
				cut = true
			default:
				seen[f] = true
				files = append(files, f)
			}
		}
		if cut {
			st.Cut = append(st.Cut, s.Title)
		}
	}
	st.Files = len(files)
	if len(files) == 0 {
		for _, s := range doc.Sections {
			st.Unchecked = append(st.Unchecked, s.Title)
		}
		return st, nil
	}
	// A path that holds [, such as src/app/[locale]/page.tsx, is read
	// literally, and as a glob only when no file has its literal name; the
	// whole trees are listed only then, or for a glob.
	patterned := slices.ContainsFunc(files, func(f string) bool { return isGlob(f) || strings.Contains(f, "[") })
	diffArgs := []string{"diff", "--name-only", "-z", "--no-renames", st.Since, "HEAD"}
	if !patterned {
		diffArgs = append(append(diffArgs, "--"), literalPaths(files)...)
	}
	diff, err := gitNames(ctx, root, diffArgs)
	if err != nil {
		return st, fmt.Errorf("compare the evidence of %s: %w", AsBuiltPath, err)
	}
	touched, held := pathSet(diff), map[string]bool{}
	var names []string // the files of both trees, read only for a pattern
	for _, rev := range []string{st.Since, "HEAD"} {
		listed, err := gitNames(ctx, root, append([]string{"ls-tree", "-r", "-z", "--name-only", rev, "--"}, literalPaths(literalOnly(files))...))
		if err != nil {
			return st, fmt.Errorf("list the evidence of %s: %w", AsBuiltPath, err)
		}
		maps.Copy(held, pathSet(listed))
		if patterned {
			all, err := gitNames(ctx, root, []string{"ls-tree", "-r", "-z", "--name-only", rev})
			if err != nil {
				return st, fmt.Errorf("list the files of %s: %w", rev, err)
			}
			names = append(names, all...)
		}
	}
	globs := map[string]bool{}
	for _, f := range files {
		if isGlob(f) || strings.Contains(f, "[") && !held[f] {
			globs[f] = true
			held[f] = slices.ContainsFunc(names, func(n string) bool { return matchGlob(f, n) })
			touched[f] = slices.ContainsFunc(diff, func(n string) bool { return matchGlob(f, n) })
		}
	}
	// A file several sections cite, such as a README, changes a section
	// only when the section cites nothing narrower.
	citedBy := map[string]int{}
	for _, s := range doc.Sections {
		for _, f := range s.Evidence {
			citedBy[f]++
		}
	}
	commits := map[string][]string{}
	for _, s := range doc.Sections {
		if len(s.Evidence) == 0 {
			st.Unchecked = append(st.Unchecked, s.Title)
			continue
		}
		stale := StaleSection{Title: s.Title, Changed: map[string][]string{}}
		missing := MissingEvidence{Title: s.Title}
		checked, own := 0, false
		for _, f := range s.Evidence {
			switch {
			case !seen[f]:
				continue
			case !held[f]:
				if globs[f] {
					f += " (the glob matches no file)"
				}
				missing.Files = append(missing.Files, f)
				continue
			}
			checked++
			own = own || citedBy[f] == 1
			if !touched[f] {
				continue
			}
			if _, done := commits[f]; !done {
				specs := literalPaths([]string{f})
				if globs[f] {
					specs = literalPaths(slices.DeleteFunc(slices.Clone(diff), func(n string) bool { return !matchGlob(f, n) }))
				}
				out, err := git(ctx, root, append([]string{"log", "--format=%h", fmt.Sprintf("-n%d", maxStaleCommits), st.Since + "..HEAD", "--"}, specs...)...)
				if err != nil {
					return st, fmt.Errorf("read the history of %s: %w", f, err)
				}
				commits[f] = strings.Fields(out)
			}
			stale.Changed[f] = commits[f]
		}
		if len(missing.Files) > 0 {
			st.Missing = append(st.Missing, missing)
		}
		if own && len(stale.Changed) > 0 && !slices.ContainsFunc(slices.Collect(maps.Keys(stale.Changed)), func(f string) bool { return citedBy[f] == 1 || !docFile(f) }) {
			// Only a doc other sections cite too changed, such as a
			// README, while the section's own evidence did not.
			st.Shared = append(st.Shared, stale)
			st.Current = append(st.Current, s.Title)
			continue
		}
		switch {
		case len(stale.Changed) > 0:
			st.Stale = append(st.Stale, stale)
		case checked > 0:
			st.Current = append(st.Current, s.Title)
		}
	}
	st.Merged = mergedChanges(ctx, root, st.Stale)
	return st, nil
}

// docFile reports whether f is a document, such as README.md, whose
// change says less about one section than a change of the code it cites.
func docFile(f string) bool {
	base := strings.ToUpper(path.Base(f))
	switch strings.ToLower(path.Ext(f)) {
	case ".md", ".mdx", ".rst", ".txt", ".adoc":
		return true
	}
	return strings.HasPrefix(base, "README") || strings.HasPrefix(base, "CHANGELOG")
}

// isGlob reports whether evidence f is a glob, such as drizzle/0003_*.sql:
// it holds * or ?. A [ alone is part of a name, as in Next.js or
// SvelteKit route folders such as [locale].
func isGlob(f string) bool { return strings.ContainsAny(f, "*?") }

// literalOnly is files without the globs.
func literalOnly(files []string) []string {
	var out []string
	for _, f := range files {
		if !isGlob(f) {
			out = append(out, f)
		}
	}
	return out
}

// mergedChanges reports whether every commit that made a section stale is
// in the base branch as the remote holds it, so the description fell
// behind changes merged already rather than in a branch still open.
func mergedChanges(ctx context.Context, root string, stale []StaleSection) bool {
	if len(stale) == 0 {
		return false
	}
	values, _ := CommittedProcess(ctx, root)
	ref := ReadBase(ctx, root, values).Commit
	if ref == "" {
		return false
	}
	for _, s := range stale {
		for _, cs := range s.Changed {
			for _, c := range cs {
				if _, err := git(ctx, root, "merge-base", "--is-ancestor", c, ref); err != nil {
					return false
				}
			}
		}
	}
	return true
}

// builtOnWarning says why builtOn is not a commit of HEAD's history, ""
// when it is one.
func builtOnWarning(ctx context.Context, root, builtOn, since string) string {
	fix := fmt.Sprintf("its evidence is compared from %s, the commit that last changed it; next time it changes, set built-on to the merge base with the base branch (git merge-base HEAD <base>)", shortSHA(since))
	if _, err := git(ctx, root, "rev-parse", "--verify", "-q", builtOn+"^{commit}"); err != nil {
		return fmt.Sprintf("built-on %s of %s is no commit of this repository, as after a squash merge of the branch it named; %s", builtOn, AsBuiltPath, fix)
	}
	if _, err := git(ctx, root, "merge-base", "--is-ancestor", builtOn, "HEAD"); err != nil {
		return fmt.Sprintf("built-on %s of %s is not in the history of HEAD; %s", builtOn, AsBuiltPath, fix)
	}
	return ""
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

// pathSet is the set of names and every folder that holds one, so that a
// cited folder counts as held, or touched, when a file in it is.
func pathSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		for p := n; p != "." && p != "/" && !set[p]; p = path.Dir(p) {
			set[p] = true
		}
	}
	return set
}

// Lines describes each stale section on one line: its title and each
// changed file with the commits that changed it.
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
		lines = append(lines, fmt.Sprintf("## %s: %s", s.Title, strings.Join(parts, "; ")))
	}
	return lines
}

// SharedLines describes each section whose shared evidence alone
// changed on one line.
func (st Staleness) SharedLines() []string {
	lines := make([]string, 0, len(st.Shared))
	for _, s := range st.Shared {
		lines = append(lines, fmt.Sprintf("## %s: %s changed, which other sections cite too; its own evidence did not, so it stays current", s.Title, strings.Join(slices.Sorted(maps.Keys(s.Changed)), ", ")))
	}
	return lines
}

// MissingLines describes each section that cites files the repository
// does not hold on one line: its title and those files.
func (st Staleness) MissingLines() []string {
	lines := make([]string, 0, len(st.Missing))
	for _, m := range st.Missing {
		lines = append(lines, fmt.Sprintf("## %s: %s", m.Title, strings.Join(m.Files, ", ")))
	}
	return lines
}

// UnreadLines describes each section with evidence it could not read on
// one line: its title and each line with why.
func (st Staleness) UnreadLines() []string {
	lines := make([]string, 0, len(st.Unread))
	for _, u := range st.Unread {
		lines = append(lines, fmt.Sprintf("## %s: %s", u.Title, strings.Join(u.Unread, "; ")))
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
