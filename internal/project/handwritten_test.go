package project

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const handRoadmap = "# Roadmap\n\nPhase 1 done; release gate G2 open.\n"

// captureWarnings points the commit warnings at a buffer.
func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	var warned bytes.Buffer
	previous := noKeyOut
	noKeyOut = &warned
	t.Cleanup(func() { noKeyOut = previous })
	return &warned
}

func TestAdoptFinishAndRequestSyncKeepAHandWrittenRoadmap(t *testing.T) {
	s, dir := adoptRepo(t)
	commitChecklistFiles(t, dir, TeamSolo)
	writeFile(t, dir, RoadmapPath, handRoadmap)
	run(t, dir, "add", RoadmapPath)
	run(t, dir, "commit", "-q", "-m", "docs: roadmap")
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	warned := captureWarnings(t)

	d, err := adoptFinish(s)
	if err != nil || d.Snapshot == "" {
		t.Fatalf("adopt finish: %+v %v", d, err)
	}
	if got := readFile(t, dir, RoadmapPath); got != handRoadmap {
		t.Errorf("adopt finish rewrote the roadmap:\n%s", got)
	}
	if files := run(t, dir, "show", "--name-only", "--format=", "HEAD"); strings.Contains(files, RoadmapPath) || !strings.Contains(files, SnapshotPath) {
		t.Errorf("records commit holds:\n%s", files)
	}
	if strings.Contains(warned.String(), RoadmapPath) {
		t.Errorf("live roadmap should be skipped without warning: %q", warned.String())
	}

	addDecision(t, s, "use SQLite")
	if _, err := SyncRequests(context.Background(), s, "demo-app"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, RoadmapPath); got != handRoadmap {
		t.Errorf("request sync rewrote the roadmap:\n%s", got)
	}
	if got := run(t, dir, "show", "HEAD:"+DecisionsPath); !strings.Contains(got, "use SQLite") {
		t.Errorf("the other rendered files are still committed:\n%s", got)
	}
}

// A hand-written file is left alone whatever its state in git, and when it
// is the only rendered path asked for, nothing is staged or committed.
func TestCommitKeepsUntrackedAndStagedHandWrittenFiles(t *testing.T) {
	dir := newRepo(t)
	s := registered(t, dir)
	captureWarnings(t)
	writeFile(t, dir, BacklogPath, "# Backlog\nmine\n")
	writeFile(t, dir, RoadmapPath, handRoadmap)
	run(t, dir, "add", RoadmapPath)
	head := run(t, dir, "rev-parse", "HEAD")

	if sha, err := Commit(context.Background(), s, "demo-app", "docs: records", BacklogPath); err != nil || sha != "" {
		t.Fatalf("commit of a hand-written file alone: %q %v", sha, err)
	}
	if run(t, dir, "rev-parse", "HEAD") != head || readFile(t, dir, BacklogPath) != "# Backlog\nmine\n" {
		t.Error("the commit changed HEAD or the file")
	}
	if _, err := Commit(context.Background(), s, "demo-app", "docs: records"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, dir, RoadmapPath); got != handRoadmap {
		t.Errorf("roadmap:\n%s", got)
	}
	if files := run(t, dir, "show", "--name-only", "--format=", "HEAD"); strings.Contains(files, BacklogPath) || strings.Contains(files, RoadmapPath) {
		t.Errorf("committed a hand-written file:\n%s", files)
	}
	if staged := run(t, dir, "diff", "--cached", "--name-only"); staged != RoadmapPath {
		t.Errorf("the user's staged roadmap changed: %q", staged)
	}
}

func TestCommitRegeneratesFilesWithAMarker(t *testing.T) {
	dir := newRepo(t)
	s := registered(t, dir)
	warned := captureWarnings(t)
	for _, rel := range RenderedPaths {
		writeFile(t, dir, rel, "---\ntitle: Previous record\n---\n"+header+"\nstale\n")
	}
	addDecision(t, s, "use SQLite")
	if _, err := Commit(context.Background(), s, "demo-app", "docs: records"); err != nil {
		t.Fatal(err)
	}
	rec, err := Load(s, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range RenderedPaths {
		want, err := Render(rec, rel)
		if err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, dir, rel); got != string(want) {
			t.Errorf("%s was not regenerated:\n%s", rel, got)
		}
	}
	if warned.Len() != 0 {
		t.Errorf("warned about generated files: %q", warned.String())
	}
}

// Files rendered before 0.22.0 carry the old header naming the kit; the
// next records commit still regenerates them, with the current header.
func TestCommitRegeneratesFilesWithTheOldHeader(t *testing.T) {
	dir := newRepo(t)
	s := registered(t, dir)
	warned := captureWarnings(t)
	old := "<!-- written by herdr-runner-kit from its project record; change it through herdr-runner-kit, not by hand -->\n"
	for _, rel := range RenderedPaths {
		writeFile(t, dir, rel, "---\ntitle: Previous record\n---\n"+old+"\nstale\n")
	}
	run(t, dir, "add", "handbook")
	run(t, dir, "commit", "-q", "-m", "docs: records of an earlier release")
	addDecision(t, s, "use SQLite")
	if sha, err := Commit(context.Background(), s, "demo-app", "docs: records"); err != nil || sha == "" {
		t.Fatalf("commit: %q %v", sha, err)
	}
	rec, err := Load(s, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range RenderedPaths {
		want, err := Render(rec, rel)
		if err != nil {
			t.Fatal(err)
		}
		got := readFile(t, dir, rel)
		if got != string(want) || !strings.Contains(got, header) || strings.Contains(got, "herdr") {
			t.Errorf("%s was not regenerated with the current header:\n%s", rel, got)
		}
	}
	if warned.Len() != 0 {
		t.Errorf("warned about generated files: %q", warned.String())
	}
}

func TestRecordsCommitPreservesEveryUnmarkedFile(t *testing.T) {
	dir := newRepo(t)
	s := registered(t, dir)
	warned := captureWarnings(t)
	originals := map[string]string{}
	for _, rel := range RenderedPaths {
		originals[rel] = "# Team document\n\nKeep this exactly.\n"
	}
	// A process standard without an earlier release's header is the team's.
	originals[ProcessPath] = "# Process\n\nOur own words.\n"
	for rel, text := range originals {
		writeFile(t, dir, rel, text)
	}
	run(t, dir, "add", "handbook")
	run(t, dir, "commit", "-q", "-m", "docs: team handbook")
	head := run(t, dir, "rev-parse", "HEAD")
	if sha, err := Commit(context.Background(), s, "demo-app", "docs: records"); err != nil || sha != "" {
		t.Fatalf("commit: %q %v", sha, err)
	}
	if got := run(t, dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("unmarked files produced a commit: %s", got)
	}
	for rel, text := range originals {
		if got := readFile(t, dir, rel); got != text {
			t.Errorf("%s changed: %q", rel, got)
		}
		// A process standard without the old opening lines needs no refresh, so no warning.
		if rel != ProcessPath && !strings.Contains(warned.String(), "warning: "+rel) {
			t.Errorf("no preservation warning for %s: %q", rel, warned.String())
		}
	}
}

func TestRecordsCommitSkipsLiveRoadmap(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprint(existing), func(t *testing.T) {
			s, dir := liveProject(t)
			captureWarnings(t)
			run(t, dir, "switch", "-q", "-c", "chore/records")
			original := header + "\n# Roadmap\nKeep existing milestones.\n"
			if existing {
				writeFile(t, dir, RoadmapPath, original)
				run(t, dir, "add", RoadmapPath)
				run(t, dir, "commit", "-q", "-m", "docs: previous roadmap")
			} else if err := os.Remove(filepath.Join(dir, RoadmapPath)); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if _, err := Commit(context.Background(), s, "demo-app", "docs: records"); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(dir, RoadmapPath))
			if existing && (err != nil || string(data) != original) {
				t.Fatalf("existing live roadmap changed: %q %v", data, err)
			}
			if !existing && !os.IsNotExist(err) {
				t.Fatalf("created a live roadmap: %q %v", data, err)
			}
		})
	}
}

func TestRestoreRenderedKeepsHandwrittenFiles(t *testing.T) {
	dir := newRepo(t)
	captureWarnings(t)
	for _, tracked := range []bool{false, true} {
		for _, rel := range RenderedPaths {
			writeFile(t, dir, rel, "# Handwritten\n")
		}
		if tracked {
			run(t, dir, "add", "handbook")
			run(t, dir, "commit", "-q", "-m", "docs: handbook")
		}
		if err := restoreRendered(context.Background(), dir); err != nil {
			t.Fatal(err)
		}
		for _, rel := range RenderedPaths {
			if got := readFile(t, dir, rel); got != "# Handwritten\n" {
				t.Errorf("rollback changed %s: %q", rel, got)
			}
		}
	}
}

func TestRestoreRenderedRespectsExplicitOwners(t *testing.T) {
	dir := newRepo(t)
	s := registered(t, dir)
	ctx := t.Context()
	if _, err := Commit(ctx, s, "demo-app", "docs: original records"); err != nil {
		t.Fatal(err)
	}
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{
		"render.project": renderHand, "render.decisions": renderOff, "render.backlog": renderHand,
	}); err != nil {
		t.Fatal(err)
	}
	for _, rel := range RenderedPaths {
		writeFile(t, dir, rel, header+"local edit\n")
		run(t, dir, "add", rel)
	}
	if err := restoreRendered(ctx, dir); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{SnapshotPath, DecisionsPath, BacklogPath} {
		if got := readFile(t, dir, rel); got != header+"local edit\n" {
			t.Errorf("rollback changed %s: %q", rel, got)
		}
	}
	if got := readFile(t, dir, RoadmapPath); got == header+"local edit\n" {
		t.Error("rollback did not restore the kit roadmap")
	}
	if got := run(t, dir, "diff", "--cached", "--name-only"); !sameSet(strings.Fields(got), []string{SnapshotPath, DecisionsPath, BacklogPath}) {
		t.Errorf("rollback changed the staged hand or off paths: %s", got)
	}
}

func TestRecordsCommitExplainsHowToRepairOwnership(t *testing.T) {
	for _, tc := range []struct{ name, standard, want string }{
		{"empty", "---\n---\n", "repair the values front matter in " + ProcessPath},
		{"bad owner", "---\nvalues:\n  render.roadmap: other\n---\n", "hrk project process set render.roadmap=hand"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newRepo(t)
			s := registered(t, dir)
			p, err := s.ProjectByName("demo-app")
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, dir, ProcessPath, tc.standard)
			run(t, dir, "add", ProcessPath)
			run(t, dir, "commit", "-qm", "docs: broken standard")
			if _, err := Commit(t.Context(), s, p.Name, "docs: records", DecisionsPath); err == nil ||
				!strings.Contains(err.Error(), ProcessPath) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("commit without recovery steps: %v", err)
			}
			if got := run(t, dir, "status", "--porcelain"); got != "" {
				t.Errorf("refused commit changed the checkout: %s", got)
			}
		})
	}
}

func TestRecordsCommitKeepsSymlink(t *testing.T) {
	dir := newRepo(t)
	s := registered(t, dir)
	captureWarnings(t)
	writeFile(t, dir, "team-roadmap.md", header+"team-owned\n")
	if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(RoadmapPath)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../team-roadmap.md", filepath.Join(dir, RoadmapPath)); err != nil {
		t.Fatal(err)
	}
	if _, err := Commit(context.Background(), s, "demo-app", "docs: records"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(filepath.Join(dir, RoadmapPath)); err != nil || got != "../../team-roadmap.md" {
		t.Fatalf("roadmap symlink replaced: %q %v", got, err)
	}
}

func TestRecordsCommitWithOnlyExtraPaths(t *testing.T) {
	dir := newRepo(t)
	s := registered(t, dir)
	captureWarnings(t)
	writeFile(t, dir, RoadmapPath, handRoadmap)
	writeFile(t, dir, "removed.md", "remove me\n")
	run(t, dir, "add", "removed.md")
	run(t, dir, "commit", "-q", "-m", "docs: temporary")
	run(t, dir, "rm", "removed.md")
	writeFile(t, dir, "unrelated.md", "stay untracked\n")
	p, err := s.ProjectByName("demo-app")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := commitRendered(context.Background(), s, p, "docs: remove temporary", []string{RoadmapPath}, "removed.md"); err != nil {
		t.Fatal(err)
	}
	if files := run(t, dir, "show", "--name-only", "--format=", "HEAD"); files != "removed.md" {
		t.Errorf("records commit included unrelated files: %q", files)
	}
	if got := readFile(t, dir, RoadmapPath); got != handRoadmap {
		t.Errorf("roadmap changed: %q", got)
	}
}

func TestFailedReleasePreservesHandwrittenRecords(t *testing.T) {
	for _, tracked := range []bool{false, true} {
		t.Run(fmt.Sprint(tracked), func(t *testing.T) {
			s, _, dir := releaseProject(t)
			captureWarnings(t)
			if !tracked {
				run(t, dir, append([]string{"rm", "-q", "-f", "--ignore-unmatch", "--"}, RenderedPaths...)...)
				run(t, dir, "commit", "-q", "-m", "docs: remove generated records")
			} else {
				for _, rel := range RenderedPaths {
					writeFile(t, dir, rel, "# Team record\n")
				}
				run(t, dir, "add", "handbook")
				run(t, dir, "commit", "-q", "-m", "docs: team records")
			}
			for _, rel := range RenderedPaths {
				writeFile(t, dir, rel, "# Team record\nLocal draft.\n")
			}
			// Even a marked live roadmap is skipped, including during rollback.
			writeFile(t, dir, RoadmapPath, header+handRoadmap)
			if tracked {
				run(t, dir, "add", DecisionsPath)
			}
			status := run(t, dir, "status", "--porcelain")
			before, head := recordJSON(t, s), run(t, dir, "rev-parse", "HEAD")
			hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
			writeFile(t, dir, ".git/hooks/pre-commit", "#!/bin/sh\necho release refused >&2\nexit 1\n")
			if err := os.Chmod(hook, 0o755); err != nil {
				t.Fatal(err)
			}
			if _, err := releaseNotes(s, "v1.3.0"); err == nil || !strings.Contains(err.Error(), "release refused") {
				t.Fatalf("expected failing release hook: %v", err)
			}
			for _, rel := range RenderedPaths {
				want := "# Team record\nLocal draft.\n"
				if rel == RoadmapPath {
					want = header + handRoadmap
				}
				if got := readFile(t, dir, rel); got != want {
					t.Errorf("failed release changed %s: %q", rel, got)
				}
			}
			if got := run(t, dir, "status", "--porcelain"); got != status {
				t.Errorf("failed release changed staging: %q, want %q", got, status)
			}
			if recordJSON(t, s) != before || run(t, dir, "rev-parse", "HEAD") != head {
				t.Error("failed release changed record or HEAD")
			}
		})
	}
}
