package project

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/skill"
)

// HandbookVersion is the handbook layout a project adopts: new projects
// from the start, running ones with hrk project handbook apply. The record
// keeps it; 0 means the project has not adopted the layout, so its missing
// handbook files only warn.
const HandbookVersion = 1

// handbookTemplates holds one content template per layout file, at its
// path under handbook/.
const handbookTemplates = skill.KitOnlyDir + "/handbook"

// HandbookDoc is one file of the standard handbook layout.
type HandbookDoc struct {
	// Path is where the file lives in a project that follows the layout.
	Path string
	// Item is the checklist file item the doc stands for, "" for a doc
	// every team keeps. The item's first path is Path, or Path's folder
	// when the item is a folder of several docs.
	Item string
	// Stage is the stage that writes the doc in a new project.
	Stage string
	// Alt are other names of the doc inside its item's folder.
	Alt []string
}

// HandbookLayout is the standard layout, in the order the stages write it.
// The kit writes the rest of handbook/product/ (project.md, roadmap.md,
// decisions.md, backlog.md, milestones/, discovery/) and
// handbook/foundation/process.md itself.
var HandbookLayout = []HandbookDoc{
	{Path: CharterPath, Stage: "spec"},
	{Path: "handbook/product/risks.md", Stage: "architecture"},
	{Path: "handbook/foundation/architecture.md", Item: "files.architecture", Stage: "architecture"},
	{Path: "handbook/foundation/test-strategy.md", Item: "files.test-strategy", Stage: "architecture"},
	{Path: "handbook/adr/README.md", Item: "files.adr", Stage: "architecture"},
	{Path: "handbook/README.md", Stage: "m0"},
	{Path: "handbook/foundation/conventions.md", Item: "files.conventions", Stage: "m0"},
	{Path: "handbook/foundation/workflow.md", Item: "files.workflow", Stage: "m0"},
	{Path: "handbook/runbooks/deployment.md", Item: "files.runbooks", Stage: "m0", Alt: []string{"deploy.md"}},
	{Path: "handbook/runbooks/rollback.md", Item: "files.runbooks", Stage: "m0"},
	{Path: "handbook/runbooks/incident.md", Item: "files.runbooks", Stage: "m0", Alt: []string{"incidents.md"}},
	{Path: "handbook/process/onboarding.md", Item: "files.onboarding", Stage: "m0"},
	{Path: "handbook/process/review.md", Item: "files.review", Stage: "m0"},
	{Path: "handbook/process/release.md", Item: "files.release", Stage: "m0"},
}

// Template returns the doc's content template.
func (d HandbookDoc) Template() ([]byte, error) {
	data, err := skill.Files.ReadFile(path.Join(handbookTemplates, strings.TrimPrefix(d.Path, "handbook/")))
	if err != nil {
		return nil, fmt.Errorf("read the handbook template of %s: %w", d.Path, err)
	}
	return data, nil
}

// HandbookSection is one required section of a doc: its "## " heading and
// the hint under it.
type HandbookSection struct {
	Title, Hint string
}

// Sections returns the required sections of the doc's template.
func (d HandbookDoc) Sections() ([]HandbookSection, error) {
	data, err := d.Template()
	if err != nil {
		return nil, err
	}
	var out []HandbookSection
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "## "):
			out = append(out, HandbookSection{Title: strings.TrimSpace(line[3:])})
		case len(out) > 0 && out[len(out)-1].Hint == "" && line != "":
			out[len(out)-1].Hint = strings.Trim(line, "_")
		}
	}
	return out, nil
}

// item returns the doc's checklist item, false for a doc every team keeps.
func (d HandbookDoc) item() (ProcessItem, bool) {
	if d.Item == "" {
		return ProcessItem{}, false
	}
	return ProcessItemByKey(d.Item)
}

// onChecklist reports whether team keeps the doc: always for a doc
// without an item, else when its item is on the team's checklist. Every
// doc counts while the team size is not set.
func (d HandbookDoc) onChecklist(team string) bool {
	it, ok := d.item()
	return !ok || team == "" || it.Level(team) != ""
}

// HandbookDocsText lists the docs that stage writes for team, one per
// line, with their sections and hints. Stage "" lists every doc with its
// section titles only, for a runner that keeps the docs up to date.
func HandbookDocsText(stage, team string) string {
	var lines []string
	for _, d := range HandbookLayout {
		if (stage != "" && d.Stage != stage) || !d.onChecklist(team) {
			continue
		}
		secs, err := d.Sections()
		if err != nil {
			continue // the layout test reads every template
		}
		parts := make([]string, len(secs))
		for i, s := range secs {
			parts[i] = s.Title
			if stage != "" {
				parts[i] += fmt.Sprintf(" (%s)", strings.TrimSuffix(s.Hint, "."))
			}
		}
		line := "- " + d.Path
		if len(parts) > 0 {
			line += ", sections: " + strings.Join(parts, "; ")
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// handbookItem reports whether a checklist item is a file of the handbook,
// which only warns while the project has not adopted the layout. A file
// the kit's own flows write is not one.
func handbookItem(it ProcessItem) bool {
	return it.Kind == KindFile && !it.KitWrites && it.Key != InitiativesKey && strings.HasPrefix(it.Paths[0], "handbook/")
}

// Actions of a handbook apply step.
const (
	HandbookAdd    = "add"    // the doc is missing: write its template
	HandbookAppend = "append" // the doc exists: append its missing sections
	HandbookKeep   = "keep"   // the doc exists with every section, or cannot take more
)

// HandbookStep is what apply does for one doc of the layout.
type HandbookStep struct {
	Doc    HandbookDoc
	Action string
	// Path is the file written, or the existing file or folder that holds
	// the doc: Doc.Path or an equivalent.
	Path string
	// Sections are the section titles appended.
	Sections []string
	// Note says why sections were not appended, "" when nothing stopped it.
	Note string
	// Pending is set for an existing file that HEAD lacks: adopting the
	// layout would require a file the repository does not hold yet.
	Pending bool
}

// Line is the step as one line of output.
func (st HandbookStep) Line() string {
	at := st.Path
	if st.Path != st.Doc.Path {
		at = fmt.Sprintf("%s as %s", st.Doc.Path, st.Path)
	}
	switch {
	case st.Action == HandbookAppend:
		return fmt.Sprintf("%-6s %s: %s", st.Action, at, strings.Join(st.Sections, ", "))
	case st.Note != "":
		return fmt.Sprintf("%-6s %s (%s)", st.Action, at, st.Note)
	}
	return fmt.Sprintf("%-6s %s", st.Action, at)
}

// HandbookApply is what ApplyHandbook did, or would do on a dry run.
type HandbookApply struct {
	Project string
	Steps   []HandbookStep
	// Adopt is set when the project had not adopted the layout yet.
	Adopt bool
	// Commit holds the files apply wrote, "" when it wrote none or on a dry
	// run.
	Commit string
	Check  ProcessCheck
}

// Changes counts the files apply adds or appends to.
func (a HandbookApply) Changes() int {
	n := 0
	for _, st := range a.Steps {
		if st.Action != HandbookKeep {
			n++
		}
	}
	return n
}

// PlanHandbook works out the steps that bring root to the standard layout
// for rec's team. A doc is found at its path, at a path values record for
// its item, or at the item's usual paths: an existing equivalent is kept
// and never duplicated. A doc in a folder item, such as a runbook, is
// added to the folder the project already uses.
func PlanHandbook(ctx context.Context, root string, rec Record, values map[string]string) ([]HandbookStep, error) {
	var steps []HandbookStep
	equivalents := HandbookEquivalents(rec)
	for _, d := range HandbookLayout {
		if !d.onChecklist(rec.Team) {
			continue
		}
		if eq := equivalents[d.Path]; eq != "" {
			if found, err := exists(root, eq); err != nil {
				return nil, err
			} else if found {
				// The repository keeps it under its own name: no duplicate,
				// and no section of the template appended to its file.
				steps = append(steps, HandbookStep{Doc: d, Path: eq, Action: HandbookKeep, Note: "its equivalent, as the adoption decided"})
				continue
			}
		}
		where, found, err := findDoc(root, d, values)
		if err != nil {
			return nil, err
		}
		st := HandbookStep{Doc: d, Path: where, Action: HandbookAdd}
		if found {
			st, err = planSections(ctx, root, st)
		} else {
			st, err = planAdd(ctx, root, st)
		}
		if err != nil {
			return nil, err
		}
		steps = append(steps, st)
	}
	return steps, nil
}

// findDoc returns the path that holds d in root and true, or the path to
// add it at and false.
func findDoc(root string, d HandbookDoc, values map[string]string) (string, bool, error) {
	it, ok := d.item()
	if !ok {
		found, err := exists(root, d.Path)
		return d.Path, found, err
	}
	if it.Key == RequestsKey {
		layout, err := requestLayout(values)
		if err != nil {
			return "", false, err
		}
		folder := layout.Dir()
		if err := checkRequestFolders(root, folder); err != nil {
			return "", false, err
		}
		found, err := exists(root, folder)
		return folder, found, err
	}
	recorded := strings.TrimSpace(values[it.Key])
	if it.Paths[0] == d.Path {
		paths := it.Paths
		if recorded != "" {
			paths = []string{recorded}
		}
		for _, p := range paths {
			if found, err := exists(root, p); err != nil || found {
				return p, found, err
			}
		}
		return paths[0], false, nil
	}
	// A folder item: the doc goes in the first folder the project has.
	folders := it.Paths
	if recorded != "" {
		folders = []string{recorded}
	}
	names := append([]string{path.Base(d.Path)}, d.Alt...)
	target := ""
	for _, f := range folders {
		for _, n := range names {
			if found, err := exists(root, path.Join(f, n)); err != nil || found {
				return path.Join(f, n), found, err
			}
		}
		if found, err := exists(root, f); err != nil {
			return "", false, err
		} else if found && target == "" {
			target = f
		}
	}
	if target == "" {
		target = folders[0]
	}
	return path.Join(target, names[0]), false, nil
}

// exists reports whether rel is in the working tree of root, without
// following a symbolic link.
func exists(root, rel string) (bool, error) {
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return false, nil
	}
	return false, err
}

// planAdd keeps a doc that is absent from the working tree but still in HEAD
// or the index, as a deleted file: writing the template would replace
// content the repository holds.
func planAdd(ctx context.Context, root string, st HandbookStep) (HandbookStep, error) {
	out, err := git(ctx, root, "status", "--porcelain", "--", st.Path)
	if err != nil {
		return st, err
	}
	if out != "" {
		st.Action, st.Note = HandbookKeep, "deleted but not committed; restore it or commit the deletion, then run apply again"
	}
	return st, nil
}

// planSections sets st to append the sections the existing file at
// st.Path lacks. Only a regular file committed without local changes takes
// sections, so apply never commits the user's own edits, and only under
// handbook/: an equivalent elsewhere, such as CONTRIBUTING.md, is kept as
// it is.
func planSections(ctx context.Context, root string, st HandbookStep) (HandbookStep, error) {
	st.Action = HandbookKeep
	if _, err := git(ctx, root, "cat-file", "-e", "HEAD:"+st.Path); err != nil {
		st.Pending, st.Note = true, "not committed; commit it, then run apply again"
		return st, nil
	}
	info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(st.Path)))
	if err != nil {
		return st, err
	}
	if !info.Mode().IsRegular() {
		return st, nil
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(st.Path)))
	if err != nil {
		return st, err
	}
	secs, err := st.Doc.Sections()
	if err != nil {
		return st, err
	}
	have := headings(data)
	for _, s := range secs {
		title := strings.ToLower(s.Title)
		// ponytail: a heading holding the section's title counts; add aliases when real docs miss
		if !slices.ContainsFunc(have, func(h string) bool { return strings.Contains(h, title) }) {
			st.Sections = append(st.Sections, s.Title)
		}
	}
	if len(st.Sections) == 0 {
		return st, nil
	}
	lacks := strings.Join(st.Sections, ", ")
	if !strings.HasPrefix(st.Path, "handbook/") {
		st.Note, st.Sections = "lacks "+lacks+"; apply appends sections only under handbook/", nil
		return st, nil
	}
	out, err := git(ctx, root, "status", "--porcelain", "--", st.Path)
	if err != nil {
		return st, err
	}
	if out != "" {
		st.Note, st.Sections = "lacks "+lacks+", but has changes not committed; commit them and run apply again", nil
		return st, nil
	}
	st.Action = HandbookAppend
	return st, nil
}

// headings returns the markdown headings of data, lowercased.
func headings(data []byte) []string {
	var out []string
	fence := false
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "```") {
			fence = !fence
		}
		if !fence && strings.HasPrefix(line, "#") {
			out = append(out, strings.ToLower(strings.TrimSpace(strings.TrimLeft(line, "#"))))
		}
	}
	return out
}

// ApplyHandbook brings project name to the standard handbook layout: it
// adds each missing doc from its template and appends the sections an
// existing doc lacks, commits those files alone in the main checkout, and
// records that the project adopted the layout. It never overwrites, moves
// or renames a file. A dry run only works out the steps.
func ApplyHandbook(ctx context.Context, s *state.Store, name string, dryRun bool) (HandbookApply, error) {
	return applyHandbook(ctx, s, name, dryRun, false)
}

// applyHandbook is ApplyHandbook; goingLive guards the commit as on a live
// project, for an adoption that applies its decisions before it goes live.
func applyHandbook(ctx context.Context, s *state.Store, name string, dryRun, goingLive bool) (HandbookApply, error) {
	p, err := s.ProjectByName(name)
	if err != nil {
		return HandbookApply{}, err
	}
	if p.Reserved {
		return HandbookApply{}, fmt.Errorf("project %s is still being set up", name)
	}
	rec, err := Load(s, name)
	if err != nil {
		return HandbookApply{}, err
	}
	if rec.Team == "" {
		return HandbookApply{}, fmt.Errorf("project %s has no team size, which decides the handbook files it keeps; ask the user (%s), then record it with: hrk project team <%s> --project %s",
			name, TeamHelp, strings.Join(Teams, "|"), name)
	}
	guard := rec
	if goingLive {
		guard.Mode = ModeLive
	}
	if !dryRun {
		unlock, err := s.LockProject(name, "checkout")
		if err != nil {
			return HandbookApply{}, err
		}
		defer unlock()
		if err := checkCheckout(ctx, s, p); err != nil {
			return HandbookApply{}, err
		}
		if err := checkLiveBase(ctx, p.Path, guard, branchHint{slug: "handbook-layout"}); err != nil {
			return HandbookApply{}, err
		}
	}
	values, err := CommittedProcess(ctx, p.Path)
	if err != nil {
		return HandbookApply{}, fmt.Errorf("%w; fix the file or remove it, then retry", err)
	}
	a := HandbookApply{Project: name, Adopt: rec.Handbook < HandbookVersion}
	if a.Steps, err = PlanHandbook(ctx, p.Path, rec, values); err != nil {
		return HandbookApply{}, err
	}
	if dryRun {
		return a, nil
	}
	var paths, added []string
	for _, st := range a.Steps {
		if st.Action == HandbookAdd {
			added = append(added, st.Path)
		}
		switch st.Action {
		case HandbookAdd:
			data, err := st.Doc.Template()
			if err == nil {
				err = writeNew(p.Path, filepath.FromSlash(st.Path), data, 0o644)
			}
			if err != nil {
				return a, errors.Join(err, partial(paths))
			}
		case HandbookAppend:
			if err := appendSections(p.Path, st); err != nil {
				return a, errors.Join(err, partial(paths))
			}
		default:
			continue
		}
		paths = append(paths, st.Path)
	}
	// Only an adoption links them: its repository's index is its own, while
	// the layout's index template names its folders already.
	if (goingLive || rec.Adoption != nil) && !slices.Contains(added, HandbookIndex) {
		linked, err := linkIndex(p.Path, added)
		if err != nil {
			return a, errors.Join(err, partial(paths))
		}
		if linked && !slices.Contains(paths, HandbookIndex) {
			paths = append(paths, HandbookIndex)
		}
	}
	if len(paths) > 0 {
		if out, err := gitLocked(ctx, p.Path, append([]string{"add", "--"}, paths...)...); err != nil {
			return a, unstage(ctx, p.Path, paths, fmt.Errorf("git add: %s", firstLine(out, err)))
		}
		msg := kitMessage(ctx, p.Path, guard, values, fmt.Sprintf("docs(handbook): standard layout, %d file(s)", len(paths)))
		if a.Commit, err = commitPaths(ctx, p.Path, msg, paths); err != nil {
			var ce *commitError
			if errors.As(err, &ce) {
				err = fmt.Errorf("commit failed: %s", ce.reason)
			}
			return a, unstage(ctx, p.Path, paths, err)
		}
	}
	if a.Adopt {
		if pending := pendingPaths(a.Steps); len(pending) > 0 {
			return a, fmt.Errorf("not adopted: %s not committed; commit them, then run apply again", strings.Join(pending, ", "))
		}
		if rec, err = Update(s, name, func(r *Record) error {
			r.Handbook = HandbookVersion
			r.Decisions = append(r.Decisions, Decision{
				At:   stamp(time.Now()),
				Text: fmt.Sprintf("adopted the standard handbook layout, %d file(s) changed", len(paths)),
			})
			return nil
		}); err != nil {
			return a, err
		}
	}
	a.Check, err = CheckProcess(ctx, p.Path, rec)
	return a, err
}

// pendingPaths returns the existing layout files HEAD lacks.
func pendingPaths(steps []HandbookStep) []string {
	var out []string
	for _, st := range steps {
		if st.Pending {
			out = append(out, st.Path)
		}
	}
	return out
}

// unstage takes the files apply staged back out of the index after cause
// stopped it, and names them so the user can commit or remove them.
func unstage(ctx context.Context, root string, paths []string, cause error) error {
	err := cause
	if out, rerr := gitLocked(ctx, root, append([]string{"reset", "-q", "--"}, paths...)...); rerr != nil {
		err = errors.Join(err, fmt.Errorf("git reset: %s", firstLine(out, rerr)))
	}
	return errors.Join(err, partial(paths))
}

// partial names the files apply wrote before it failed, so the user can
// commit or remove them.
func partial(paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	return fmt.Errorf("apply already wrote %s and committed nothing; review them, then commit them or undo them with git, and run apply again",
		strings.Join(paths, ", "))
}

// appendSections appends st's sections, each with its hint, to the end of
// the existing file at st.Path.
func appendSections(root string, st HandbookStep) error {
	secs, err := st.Doc.Sections()
	if err != nil {
		return err
	}
	full := filepath.Join(root, filepath.FromSlash(st.Path))
	if resolved, err := filepath.EvalSymlinks(filepath.Dir(full)); err != nil {
		return fmt.Errorf("resolve %s: %w", filepath.Dir(full), err)
	} else if resolved != root && !state.Within(root, resolved) {
		return fmt.Errorf("%s leads outside %s", st.Path, root)
	}
	old, err := os.ReadFile(full)
	if err != nil {
		return err
	}
	var b strings.Builder
	if len(old) > 0 && !bytes.HasSuffix(old, []byte("\n")) {
		b.WriteString("\n")
	}
	for _, s := range secs {
		if slices.Contains(st.Sections, s.Title) {
			fmt.Fprintf(&b, "\n## %s\n\n_%s_\n", s.Title, s.Hint)
		}
	}
	f, err := os.OpenFile(full, os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", st.Path, err)
	}
	_, err = f.WriteString(b.String())
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("append to %s: %w", st.Path, err)
	}
	return nil
}

// HandbookIndex is the handbook's index, which links its files.
const HandbookIndex = "handbook/README.md"

// indexSection is the section of the handbook index linkIndex keeps.
const indexSection = "## Standard layout files"

// linkIndex links each file of added the handbook index of root does not
// link yet, in a section of its own, so that a repository whose layout
// check wants every handbook file linked from the index keeps passing. A
// later run adds to that section. It reports whether it changed the
// index; an index root lacks is left out.
func linkIndex(root string, added []string) (bool, error) {
	full := filepath.Join(root, filepath.FromSlash(HandbookIndex))
	data, err := os.ReadFile(full)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	var links []string
	for _, p := range added {
		if p == HandbookIndex {
			continue
		}
		rel, ok := strings.CutPrefix(p, "handbook/")
		if !ok {
			rel = "../" + p
		}
		linked := regexp.MustCompile(`\]\((?:\./)?` + regexp.QuoteMeta(rel) + `(?:#[^)]*)?\)`)
		if !linked.Match(data) {
			links = append(links, fmt.Sprintf("- [%s](%s)", path.Base(p), rel))
		}
	}
	if len(links) == 0 {
		return false, nil
	}
	text := strings.TrimRight(string(data), "\n")
	list := strings.Join(links, "\n")
	if i := strings.Index(text, "\n"+indexSection+"\n"); i >= 0 {
		// Add to the end of the section, before the next one.
		end := len(text)
		if j := strings.Index(text[i+1:], "\n## "); j >= 0 {
			end = i + 1 + j
		}
		text = strings.TrimRight(text[:end], "\n") + "\n" + list + "\n" + text[end:]
	} else {
		text += "\n\n" + indexSection + "\n\n" + list
	}
	return true, os.WriteFile(full, []byte(strings.TrimRight(text, "\n")+"\n"), 0o644)
}

// HandbookEquivalents maps a file of the standard handbook layout to the
// file the repository keeps in its place, as the adoption decided: a gap
// whose area is the layout path, decided keep, with the existing file's
// path as its value. handbook apply then adds no duplicate of it.
func HandbookEquivalents(rec Record) map[string]string {
	out := map[string]string{}
	if rec.Adoption == nil {
		return out
	}
	for _, g := range rec.Adoption.Gaps {
		if g.Choice != GapKeep || !IsLayoutDoc(g.Area) {
			continue
		}
		if p, ok := evidencePath(strings.Trim(g.Value, "`")); ok {
			out[g.Area] = p
		}
	}
	return out
}

// IsLayoutDoc reports whether rel is a file of the standard layout.
func IsLayoutDoc(rel string) bool {
	return slices.ContainsFunc(HandbookLayout, func(d HandbookDoc) bool { return d.Path == rel })
}
