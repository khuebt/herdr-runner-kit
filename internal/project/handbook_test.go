package project

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
	"github.com/khuebt/herdr-runner-kit/skill"
)

func TestHandbookLayoutMatchesTemplatesAndChecklist(t *testing.T) {
	paths := map[string]bool{}
	for _, rel := range AdoptionDocs {
		paths[strings.TrimPrefix(rel, "handbook/")] = true
	}
	for _, d := range HandbookLayout {
		paths[strings.TrimPrefix(d.Path, "handbook/")] = true
		secs, err := d.Sections()
		if err != nil || len(secs) == 0 {
			t.Errorf("%s: sections %v %v", d.Path, secs, err)
		}
		for _, s := range secs {
			if s.Hint == "" {
				t.Errorf("%s: section %s has no hint", d.Path, s.Title)
			}
		}
		if d.Item == "" {
			continue
		}
		it, ok := ProcessItemByKey(d.Item)
		if !ok || !handbookItem(it) || (it.Paths[0] != d.Path && path.Dir(d.Path) != it.Paths[0]) {
			t.Errorf("%s: item %s is not a handbook file item whose first path holds it: %+v", d.Path, d.Item, it)
		}
	}
	if err := fs.WalkDir(skill.Files, handbookTemplates, func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() && !paths[strings.TrimPrefix(p, handbookTemplates+"/")] {
			t.Errorf("template %s belongs to no doc of the layout and is no adoption doc", p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, it := range Checklist {
		if handbookItem(it) && !slices.ContainsFunc(HandbookLayout, func(d HandbookDoc) bool { return d.Item == it.Key }) {
			t.Errorf("handbook item %s has no doc in the layout", it.Key)
		}
	}
	arch, _ := HandbookLayout[2].Sections()
	if titles := sectionTitles(arch); !slices.Equal(titles, []string{"Components", "Data model", "Interfaces", "Deployment view", "Decisions"}) {
		t.Errorf("architecture sections = %v", titles)
	}
}

func sectionTitles(secs []HandbookSection) []string {
	out := make([]string, len(secs))
	for i, s := range secs {
		out[i] = s.Title
	}
	return out
}

func TestNewProjectsFollowTheHandbookLayout(t *testing.T) {
	s := openStore(t)
	c, err := Create(context.Background(), s, &fakeWorkspaces{}, ideaOptions(scratch(t)))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := Load(s, c.Name)
	if err != nil || rec.Handbook != HandbookVersion {
		t.Fatalf("new project handbook = %d", rec.Handbook)
	}
	if snap := run(t, c.Path, "show", "HEAD:"+SnapshotPath); !strings.Contains(snap, "\nhandbook: 1\n") {
		t.Errorf("snapshot lacks the marker:\n%s", snap)
	}

	rec.Team = TeamSolo
	d := milestoneStageData(rec)
	render := func(name string, d StageData) string {
		t.Helper()
		st, err := LoadStage(name)
		if err != nil {
			t.Fatal(err)
		}
		got, err := st.Render(task.Claude, d)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for stage, want := range map[string][]string{
		"architecture": {
			"- handbook/foundation/architecture.md, sections: Components (", "Deployment view (", "Decisions (",
			"- handbook/foundation/test-strategy.md, sections: Test pyramid (", "CI checks (", "Definition of done (",
			"- handbook/adr/README.md", "- handbook/product/risks.md",
		},
		"m0": {
			"- handbook/README.md", "- handbook/foundation/conventions.md, sections: Naming (", "- handbook/foundation/workflow.md, sections: Branches (",
			"runbooks/ for deployment, rollback and incidents; process/ for onboarding, review and release",
		},
		"spec":  {"- handbook/product/charter.md, sections: Vision (", "Working rules ("},
		"close": {"The project follows the standard handbook layout", "- handbook/foundation/test-strategy.md, sections: Test pyramid; CI checks; Definition of done\n"},
	} {
		got := render(stage, d)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s prompt lacks %q:\n%s", stage, w, got)
			}
		}
	}
	if got := render("m0", d); strings.Contains(got, "handbook/process/review.md") || strings.Contains(got, "handbook/runbooks/") {
		t.Errorf("a solo m0 prompt lists files off its checklist:\n%s", got)
	}
	d.Team = TeamSmall
	if got := render("close", d); !strings.Contains(got, "- handbook/runbooks/rollback.md, sections: When to roll back; Steps; Verify\n") {
		t.Errorf("a small team's close lacks the runbooks:\n%s", got)
	}
	d.Handbook = false
	if got := render("close", d); strings.Contains(got, "standard handbook layout") || strings.Contains(got, "runbooks/rollback.md") {
		t.Errorf("close of a project that did not adopt the layout asks for it:\n%s", got)
	}
}

// runningProject registers a small team's repository that keeps its docs
// its own way: part of the architecture, a deploy runbook under
// operations/, conventions under docs/ and a test strategy being edited.
func runningProject(t *testing.T) (*state.Store, string) {
	t.Helper()
	s, _, dir := teamProject(t, TeamSmall, processValues(TeamSmall, nil))
	writeFile(t, dir, "handbook/foundation/architecture.md", "# Our architecture\n\nKeep me.\n\n## System components\n\nweb, api")
	writeFile(t, dir, "handbook/operations/deploy.md", "# Deploy\n\nrun deploy.sh\n")
	writeFile(t, dir, "docs/code-standards.md", "# Code standards\n")
	writeFile(t, dir, "handbook/foundation/test-strategy.md", "# Tests\n")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", "docs: our handbook")
	writeFile(t, dir, "handbook/foundation/test-strategy.md", "# Tests\n\nedited, not committed\n")
	return s, dir
}

func stepAt(steps []HandbookStep, doc string) HandbookStep {
	i := slices.IndexFunc(steps, func(st HandbookStep) bool { return st.Doc.Path == doc })
	if i < 0 {
		return HandbookStep{}
	}
	return steps[i]
}

func TestHandbookApplyAddsOnlyWhatIsMissing(t *testing.T) {
	s, dir := runningProject(t)
	read := func(rel string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	head, status := run(t, dir, "rev-parse", "HEAD"), run(t, dir, "status", "--porcelain")

	dry, err := ApplyHandbook(context.Background(), s, "demo-app", true)
	if err != nil || !dry.Adopt || dry.Commit != "" {
		t.Fatalf("dry run: %+v %v", dry, err)
	}
	if run(t, dir, "rev-parse", "HEAD") != head || run(t, dir, "status", "--porcelain") != status || load(t, s).Handbook != 0 {
		t.Fatal("a dry run changed the repository or the record")
	}
	for doc, want := range map[string]string{
		"handbook/foundation/architecture.md":  "append handbook/foundation/architecture.md: Data model, Interfaces, Deployment view, Decisions",
		"handbook/runbooks/deployment.md":      "append handbook/runbooks/deployment.md as handbook/operations/deploy.md: Prerequisites, Steps, Verify",
		"handbook/runbooks/rollback.md":        "add    handbook/runbooks/rollback.md as handbook/operations/rollback.md",
		"handbook/foundation/conventions.md":   "keep   handbook/foundation/conventions.md as docs/code-standards.md (lacks Naming, Folder layout, Code conventions, Module boundaries; apply appends sections only under handbook/)",
		"handbook/foundation/test-strategy.md": "keep   handbook/foundation/test-strategy.md (lacks Test pyramid, CI checks, Definition of done, but has changes not committed; commit them and run apply again)",
		"handbook/process/review.md":           "add    handbook/process/review.md",
	} {
		if got := stepAt(dry.Steps, doc).Line(); got != want {
			t.Errorf("%s: %q, want %q", doc, got, want)
		}
	}

	a, err := ApplyHandbook(context.Background(), s, "demo-app", false)
	if err != nil || a.Commit == "" || a.Changes() != dry.Changes() {
		t.Fatalf("apply: %+v %v", a, err)
	}
	if got := read("handbook/foundation/architecture.md"); !strings.HasPrefix(got, "# Our architecture\n\nKeep me.\n\n## System components\n\nweb, api\n\n## Data model\n\n_") ||
		strings.Count(got, "## Components") != 0 || !strings.Contains(got, "## Decisions\n") {
		t.Errorf("architecture.md:\n%s", got)
	}
	if got := read("handbook/operations/deploy.md"); !strings.HasPrefix(got, "# Deploy\n\nrun deploy.sh\n\n## Prerequisites\n") {
		t.Errorf("deploy.md:\n%s", got)
	}
	if got := read("handbook/foundation/test-strategy.md"); got != "# Tests\n\nedited, not committed\n" {
		t.Errorf("a file with local changes was touched:\n%s", got)
	}
	if got := read("docs/code-standards.md"); got != "# Code standards\n" {
		t.Errorf("a file outside handbook/ was touched:\n%s", got)
	}
	for _, rel := range []string{"handbook/runbooks", "handbook/foundation/conventions.md", "handbook/foundation/test-strategy.md.orig"} {
		if _, err := os.Lstat(filepath.Join(dir, rel)); err == nil {
			t.Errorf("apply duplicated an equivalent: %s", rel)
		}
	}
	committed := strings.Fields(run(t, dir, "show", "--name-only", "--format=", "HEAD"))
	for _, want := range []string{"handbook/README.md", "handbook/product/charter.md", "handbook/foundation/workflow.md", "handbook/operations/rollback.md", "handbook/operations/incident.md", "handbook/process/release.md", "handbook/adr/README.md"} {
		if !slices.Contains(committed, want) {
			t.Errorf("commit lacks %s: %v", want, committed)
		}
	}
	if slices.Contains(committed, "handbook/foundation/test-strategy.md") || run(t, dir, "status", "--porcelain") != status {
		t.Errorf("apply committed or left more than its files: %v\n%s", committed, run(t, dir, "status", "--porcelain"))
	}
	rec := load(t, s)
	if rec.Handbook != HandbookVersion || !a.Check.Handbook || !strings.Contains(rec.Decisions[len(rec.Decisions)-1].Text, "adopted the standard handbook layout") {
		t.Errorf("record after apply: handbook %d check %+v", rec.Handbook, a.Check)
	}

	head = run(t, dir, "rev-parse", "HEAD")
	again, err := ApplyHandbook(context.Background(), s, "demo-app", false)
	if err != nil || again.Changes() != 0 || again.Commit != "" || again.Adopt || run(t, dir, "rev-parse", "HEAD") != head {
		t.Fatalf("apply again: %+v %v", again, err)
	}
	if _, err := Commit(context.Background(), s, "demo-app", "docs(project): records"); err != nil {
		t.Fatal(err)
	}
	if _, rec, err := Register(context.Background(), openStore(t), dir, "", "", ""); err != nil || rec.Handbook != HandbookVersion {
		t.Errorf("register imported handbook %d: %v", rec.Handbook, err)
	}
}

func TestHandbookApplyNeedsATeamAndFollowsIt(t *testing.T) {
	dir := newRepo(t)
	s := openStore(t)
	if _, _, err := Register(context.Background(), s, dir, "", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyHandbook(context.Background(), s, "demo-app", true); err == nil || !strings.Contains(err.Error(), "no team size") {
		t.Fatalf("apply without a team: %v", err)
	}
	if _, err := SetTeam(s, "demo-app", TeamSolo); err != nil {
		t.Fatal(err)
	}
	dry, err := ApplyHandbook(context.Background(), s, "demo-app", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range dry.Steps {
		if st.Doc.Item == "files.runbooks" || st.Doc.Item == "files.onboarding" || st.Doc.Item == "files.review" || st.Doc.Item == "files.release" || st.Action != HandbookAdd {
			t.Errorf("solo step %q", st.Line())
		}
	}
	if stepAt(dry.Steps, "handbook/foundation/workflow.md").Action != HandbookAdd {
		t.Error("a solo team lacks the workflow")
	}
}

func TestHandbookApplyKeepsADeletedCommittedFile(t *testing.T) {
	s, _, dir := teamProject(t, TeamSmall, processValues(TeamSmall, nil))
	writeFile(t, dir, "handbook/foundation/conventions.md", "our rules\n")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", "docs: rules")
	if err := os.Remove(filepath.Join(dir, "handbook/foundation/conventions.md")); err != nil {
		t.Fatal(err)
	}
	want := "keep   handbook/foundation/conventions.md (deleted but not committed; restore it or commit the deletion, then run apply again)"
	if dry, err := ApplyHandbook(context.Background(), s, "demo-app", true); err != nil || stepAt(dry.Steps, "handbook/foundation/conventions.md").Line() != want {
		t.Fatalf("dry run: %q %v", stepAt(dry.Steps, "handbook/foundation/conventions.md").Line(), err)
	}
	if _, err := ApplyHandbook(context.Background(), s, "demo-app", false); err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "show", "HEAD:handbook/foundation/conventions.md"); got != "our rules" {
		t.Errorf("apply replaced the committed file: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(dir, "handbook/foundation/conventions.md")); err == nil {
		t.Error("apply wrote the deleted file back")
	}
	// A deletion staged but not committed is kept the same way.
	run(t, dir, "rm", "-q", "handbook/foundation/workflow.md")
	if dry, err := ApplyHandbook(context.Background(), s, "demo-app", true); err != nil || stepAt(dry.Steps, "handbook/foundation/workflow.md").Action != HandbookKeep {
		t.Errorf("a staged deletion: %+v %v", stepAt(dry.Steps, "handbook/foundation/workflow.md"), err)
	}
}

// failedApply runs apply on a small team's project where the first try
// fails: wantErr must be in its error, the index must hold nothing, and the
// record must not have adopted the layout; fix then removes the cause.
func failedApply(t *testing.T, s *state.Store, dir, wantErr string, fix func()) {
	t.Helper()
	head := run(t, dir, "rev-parse", "HEAD")
	if _, err := ApplyHandbook(context.Background(), s, "demo-app", false); err == nil || !strings.Contains(err.Error(), wantErr) {
		t.Fatalf("first apply: %v, want %q", err, wantErr)
	}
	if got := run(t, dir, "diff", "--cached", "--name-only"); got != "" || run(t, dir, "rev-parse", "HEAD") != head || load(t, s).Handbook != 0 {
		t.Fatalf("a failed apply left staged files %q, a commit or a record", got)
	}
	// A rerun neither adopts nor reports a clean layout while files are uncommitted.
	a, err := ApplyHandbook(context.Background(), s, "demo-app", false)
	if err == nil || !strings.Contains(err.Error(), "not adopted: ") || !strings.Contains(err.Error(), "handbook/process/review.md") || a.Commit != "" {
		t.Fatalf("rerun: %+v %v", a, err)
	}
	if got := stepAt(a.Steps, "handbook/process/review.md"); got.Action != HandbookKeep || !got.Pending || !strings.Contains(got.Note, "not committed") {
		t.Errorf("rerun step: %+v", got)
	}
	if load(t, s).Handbook != 0 {
		t.Fatal("a rerun adopted the layout with files uncommitted")
	}
	// Once the user fixes the cause and commits the files, the next run adopts and writes nothing.
	fix()
	run(t, dir, "add", "-f", "-A")
	run(t, dir, "commit", "-q", "-m", "docs: handbook")
	done, err := ApplyHandbook(context.Background(), s, "demo-app", false)
	if err != nil || done.Changes() != 0 || done.Commit != "" || !done.Adopt || load(t, s).Handbook != HandbookVersion {
		t.Fatalf("run after the commit: %+v %v", done, err)
	}
}

func TestHandbookApplyFailedAddIsUndoneAndNotAdopted(t *testing.T) {
	s, _, dir := teamProject(t, TeamSmall, processValues(TeamSmall, nil))
	writeFile(t, dir, ".gitignore", "handbook/process/\n")
	failedApply(t, s, dir, "git add", func() {})
}

func TestHandbookApplyFailedCommitIsUndoneAndNotAdopted(t *testing.T) {
	s, _, dir := teamProject(t, TeamSmall, processValues(TeamSmall, nil))
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho refused by the hook >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	failedApply(t, s, dir, "commit failed: refused by the hook", func() {
		if err := os.Remove(hook); err != nil {
			t.Fatal(err)
		}
	})
}

func TestHandbookApplyUsesAnExistingADRFolder(t *testing.T) {
	s, _, dir := teamProject(t, TeamSmall, processValues(TeamSmall, nil))
	writeFile(t, dir, "docs/adr/0001-a.md", "# ADR 1\n")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", "docs: adr")
	dry, err := ApplyHandbook(context.Background(), s, "demo-app", true)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := stepAt(dry.Steps, "handbook/adr/README.md").Line(), "add    handbook/adr/README.md as docs/adr/README.md"; got != want {
		t.Errorf("adr step %q, want %q", got, want)
	}
}

// Only an adoption links new handbook files from the repository's own
// index: once, under one section, and by real links.
func TestHandbookIndexLinksDuringAnAdoptionOnly(t *testing.T) {
	s, dir := runningProject(t)
	writeFile(t, dir, HandbookIndex, "# Handbook\n\nSee foundation/architecture.md for the design.\n")
	run(t, dir, "add", HandbookIndex)
	run(t, dir, "commit", "-q", "-m", "docs: index")
	if _, err := ApplyHandbook(context.Background(), s, "demo-app", false); err != nil {
		t.Fatal(err)
	}
	if index := readFile(t, dir, HandbookIndex); strings.Contains(index, indexSection) {
		t.Errorf("a project that is not adopting got index links:\n%s", index)
	}

	dir = t.TempDir()
	writeFile(t, dir, HandbookIndex, "# Handbook\n\nSee foundation/architecture.md for the design.\n\n## Other\n\n- x\n")
	if ok, err := linkIndex(dir, []string{"handbook/foundation/architecture.md"}); !ok || err != nil {
		t.Fatalf("first link: %v %v", ok, err)
	}
	if ok, err := linkIndex(dir, []string{"handbook/foundation/architecture.md", "handbook/product/risks.md"}); !ok || err != nil {
		t.Fatalf("second link: %v %v", ok, err)
	}
	if ok, err := linkIndex(dir, []string{"handbook/product/risks.md"}); ok || err != nil {
		t.Fatalf("a linked file again: %v %v", ok, err)
	}
	want := "# Handbook\n\nSee foundation/architecture.md for the design.\n\n## Other\n\n- x\n\n" + indexSection +
		"\n\n- [architecture.md](foundation/architecture.md)\n- [risks.md](product/risks.md)\n"
	if index := readFile(t, dir, HandbookIndex); index != want {
		t.Errorf("index:\n%s\nwant:\n%s", index, want)
	}
}
