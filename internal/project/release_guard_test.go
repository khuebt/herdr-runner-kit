package project

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// setProcessValue commits value for key in the process standard on the
// current branch of dir, written as it is, without the checks the process
// standard runs, as a hand edit would.
func setProcessValue(t *testing.T, dir, key, value string) {
	t.Helper()
	const placeholder = "placeholder-value.md"
	values, err := CommittedProcess(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	values[key] = placeholder
	data, err := RenderProcess(values)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), placeholder) {
		t.Fatalf("the rendered process standard lacks the value of %s", key)
	}
	writeFile(t, dir, ProcessPath, strings.ReplaceAll(string(data), placeholder, value))
	run(t, dir, "commit", "-q", "-am", "docs: process "+key)
}

// mainCheckoutRunner records a runner of the project working in its main
// checkout, which makes the checkout busy, and returns a func that
// finishes it.
func mainCheckoutRunner(t *testing.T, s *state.Store) func() {
	t.Helper()
	tk := &task.Task{
		Kind: "fix", Agent: "claude", Title: "busy", Owner: task.ProjectOwner("demo-app"),
		Project: "demo-app", Gate: task.GateAuto, Status: task.Running,
	}
	if err := s.Create(tk); err != nil {
		t.Fatal(err)
	}
	return func() {
		if _, err := s.Update(tk.ID, func(x *task.Task) error { x.Status = task.Done; return nil }); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReleaseNotesRecordsTheReleaseOfEveryRequest(t *testing.T) {
	s, _, dir := releaseProject(t)
	var reqs []Request
	for i := 100; i < 140; i++ {
		key := fmt.Sprintf("GCD-%d", i)
		reqs = append(reqs, Request{Key: key, Title: "Change " + key, Status: RequestMerged, Opened: requestAt})
		writeFile(t, dir, (RequestLayout{}).RequestCardPath(key), cardText(key, fmt.Sprintf("Change number %d.", i)))
	}
	addRequests(t, s, reqs...)
	run(t, dir, "add", RequestsDir)
	run(t, dir, "commit", "-q", "-m", "docs: cards")
	n, err := releaseNotes(s, "v1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if len(n.Released) != 43 {
		t.Fatalf("released %d requests", len(n.Released))
	}
	rec, err := Load(s, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range rec.Requests {
		if q.Key == "GCD-11" {
			continue
		}
		if q.Status != RequestReleased || q.Release == nil || *q.Release != (RequestRelease{Version: "v1.3.0", Date: "2026-12-12"}) {
			t.Errorf("%s: %s %+v", q.Key, q.Status, q.Release)
		}
	}
	if last := rec.Decisions[len(rec.Decisions)-1].Text; last != "released v1.3.0 dated 2026-12-12: 43 request(s)" {
		t.Errorf("decision %q", last)
	}
	backlog := readFile(t, dir, BacklogPath)
	if !strings.Contains(backlog, "| [GCD-139](requests/GCD-139.md) | Change GCD-139 | - | released | - | 2026-12-11 | v1.3.0 (2026-12-12) |") {
		t.Errorf("backlog lacks the release of the last request:\n%s", backlog)
	}
	// The snapshot carries the release, and a later binary reads it back.
	snap, err := ParseSnapshot([]byte(readFile(t, dir, SnapshotPath)))
	if err != nil {
		t.Fatal(err)
	}
	if q, _ := findRequest(&snap, "GCD-139"); q.Release == nil || q.Release.Version != "v1.3.0" {
		t.Errorf("snapshot release of GCD-139: %+v", q.Release)
	}
}

func TestRequestReleaseIsChecked(t *testing.T) {
	r := &RequestRelease{Version: "v1.3.0", Date: "2026-12-12"}
	for _, c := range []struct {
		q    Request
		want string
	}{
		{Request{Key: "GCD-1", Status: RequestReleased, Release: r}, ""},
		{Request{Key: "GCD-1", Status: RequestReleased}, ""},
		{Request{Key: "GCD-1", Status: RequestMerged, Release: r}, "is merged but records release v1.3.0"},
		{Request{Key: "GCD-1", Status: RequestReleased, Release: &RequestRelease{Version: "v 1", Date: "2026-12-12"}}, "release version"},
		{Request{Key: "GCD-1", Status: RequestReleased, Release: &RequestRelease{Version: "v1", Date: "12/12/2026"}}, "release day"},
	} {
		err := checkRequests([]Request{c.q})
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%+v: %v, want %q", c.q, err, c.want)
		}
	}
}

func TestPrependReleaseBelowUnreleasedAndInTheFilesLineEndings(t *testing.T) {
	for _, h := range []string{"## [Unreleased]", "## Unreleased", "## unreleased", "## [UNRELEASED](https://example.com/compare/v1.2.0...HEAD)"} {
		old := "# Changelog\n\n" + h + "\n\n- wip\n\n## [1.2.0] - 2026-12-01\n\n- Old.\n"
		got, err := prependRelease([]byte(old), "v1.3.0", "2026-12-12", []string{"A."})
		want := "# Changelog\n\n" + h + "\n\n- wip\n\n## v1.3.0 — 2026-12-12\n\n- A.\n\n## [1.2.0] - 2026-12-01\n\n- Old.\n"
		if err != nil || string(got) != want {
			t.Errorf("%s: %v\n%s", h, err, got)
		}
	}
	for _, c := range []struct{ name, old, want string }{
		{"unreleased only", "# Changelog\n\n## [Unreleased]\n- wip\n", "# Changelog\n\n## [Unreleased]\n- wip\n\n## v1.3.0 — 2026-12-12\n\n- A.\n"},
		{"no blank line before the release", "## [Unreleased]\n- wip\n## [1.2.0]\n- Old.\n", "## [Unreleased]\n- wip\n\n## v1.3.0 — 2026-12-12\n\n- A.\n\n## [1.2.0]\n- Old.\n"},
		{"crlf", "# Changelog\r\n\r\n## 1.2.0\r\n\r\n- Old.\r\n", "# Changelog\r\n\r\n## v1.3.0 — 2026-12-12\r\n\r\n- A.\r\n\r\n## 1.2.0\r\n\r\n- Old.\r\n"},
		{"crlf without a release", "# Changes\r\n\r\nNothing.\r\n", "# Changes\r\n\r\nNothing.\r\n\r\n## v1.3.0 — 2026-12-12\r\n\r\n- A.\r\n"},
	} {
		got, err := prependRelease([]byte(c.old), "v1.3.0", "2026-12-12", []string{"A."})
		if err != nil || string(got) != c.want {
			t.Errorf("%s: %v\n%q", c.name, err, got)
		}
	}
	if _, err := prependRelease([]byte("## [Unreleased]\n\n## V1.3.0\n"), "v1.3.0", "2026-12-12", nil); err == nil {
		t.Error("V1.3.0 is v1.3.0 again")
	}
}

func TestReleaseNotesUndoesAFailedCommit(t *testing.T) {
	s, _, dir := releaseProject(t)
	t.Cleanup(func() { CommitHook = nil })
	before, head, changelog := recordJSON(t, s), run(t, dir, "rev-parse", "HEAD"), readFile(t, dir, "CHANGELOG.md")
	undone := func(what string, err error, want ...string) {
		t.Helper()
		want = append(want, "nothing is released", "retry with:\n  hrk project release notes --version v1.3.0 --date 2026-12-12 --project demo-app")
		for _, w := range want {
			if err == nil || !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %v, want %q", what, err, w)
			}
		}
		if recordJSON(t, s) != before || run(t, dir, "rev-parse", "HEAD") != head || readFile(t, dir, "CHANGELOG.md") != changelog {
			t.Errorf("%s changed the record, the changelog or HEAD", what)
		}
		if st := run(t, dir, "status", "--porcelain"); st != "" {
			t.Errorf("%s left changes: %s", what, st)
		}
	}

	// A refusal inside the commit, after the changelog is written.
	CommitHook = func() error { return errors.New("a branch switch got in") }
	_, err := releaseNotes(s, "v1.3.0")
	undone("refusal in the commit", err, "a branch switch got in")
	CommitHook = nil

	// A hook that fails the commit: its hand commit would release nothing.
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	writeFile(t, filepath.Dir(hook), "pre-commit", "#!/bin/sh\necho hook says no >&2\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = releaseNotes(s, "v1.3.0")
	undone("failing hook", err, "commit failed: hook says no")
	if err != nil && strings.Contains(err.Error(), "commit them with") {
		t.Errorf("failing hook offers a hand commit: %v", err)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}

	// The commit is made, but the release cannot be recorded: the error
	// says how to undo the commit, and the retry then works.
	CommitHook = func() error {
		_, err := Update(s, "demo-app", func(r *Record) error {
			q, err := findRequest(r, "GCD-9")
			if err == nil {
				q.Status = RequestInReview
			}
			return err
		})
		return err
	}
	_, err = releaseNotes(s, "v1.3.0")
	CommitHook = nil
	if err == nil || !strings.Contains(err.Error(), "the requests are not recorded released; undo the commit with:") ||
		!strings.Contains(err.Error(), "reset --keep") || !strings.Contains(err.Error(), "retry with:") {
		t.Fatalf("unrecorded release: %v", err)
	}
	run(t, dir, "reset", "-q", "--keep", "HEAD~1")
	n, err := releaseNotes(s, "v1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(n.Released, []string{"GCD-10", "GCD-12"}) || strings.Count(readFile(t, dir, "CHANGELOG.md"), "## v1.3.0") != 1 {
		t.Errorf("retry released %v:\n%s", n.Released, readFile(t, dir, "CHANGELOG.md"))
	}
}

func TestReleaseNotesRefusesBeforeWriting(t *testing.T) {
	s, _, dir := releaseProject(t)
	base := run(t, dir, "rev-parse", "HEAD")
	refused := func(what, want string) {
		t.Helper()
		before, head := recordJSON(t, s), run(t, dir, "rev-parse", "HEAD")
		status := run(t, dir, "status", "--porcelain")
		_, err := releaseNotes(s, "v1.3.0")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
		if recordJSON(t, s) != before || run(t, dir, "rev-parse", "HEAD") != head || run(t, dir, "status", "--porcelain") != status {
			t.Errorf("%s changed the record, the checkout or HEAD", what)
		}
		run(t, dir, "reset", "-q", "--hard", base)
	}

	finish := mainCheckoutRunner(t, s)
	refused("busy checkout", "in the main checkout of demo-app")
	finish()

	mergeHead := run(t, dir, "rev-parse", "--path-format=absolute", "--git-path", "MERGE_HEAD")
	writeFile(t, filepath.Dir(mergeHead), "MERGE_HEAD", base+"\n")
	refused("merge in progress", "a merge in progress") // its reset ends the merge

	writeFile(t, dir, "CHANGELOG.md", "# Changelog\n\n## [1.3.0](https://example.com) (2026-12-10)\n\n- Out already.\n")
	run(t, dir, "commit", "-q", "-am", "docs: changelog")
	refused("version already in the changelog", "CHANGELOG.md: it already has a heading for v1.3.0")

	run(t, dir, "rm", "-q", "CHANGELOG.md")
	if err := os.Symlink("README.md", filepath.Join(dir, "CHANGELOG.md")); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", "CHANGELOG.md")
	run(t, dir, "commit", "-q", "-m", "docs: linked changelog")
	refused("changelog through a link", "CHANGELOG.md is not a regular file")

	run(t, dir, "rm", "-q", (RequestLayout{}).RequestCardPath("GCD-9"))
	if err := os.Symlink("GCD-10.md", filepath.Join(dir, (RequestLayout{}).RequestCardPath("GCD-9"))); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", (RequestLayout{}).RequestCardPath("GCD-9"))
	run(t, dir, "commit", "-q", "-m", "docs: linked card")
	refused("card through a link", (RequestLayout{}).RequestCardPath("GCD-9")+" is committed as something other than a regular file")

	commitCard(t, dir, "GCD-9", "Call +84 912 345 678 for the new search.")
	refused("contact details in a line", "the changelog line of GCD-9 looks like it holds personal contact details")

	commitCard(t, dir, "GCD-9", "GCD-9")
	refused("a line of keys only", "the changelog line of GCD-9 holds nothing but ticket keys")

	commitCard(t, dir, "GCD-9", "Search by name (PROJ-77).")
	refused("a key of another project", "still holds PROJ-77")

	setProcessValue(t, dir, "files.changelog", "NOTES.md")
	writeFile(t, filepath.Join(dir, ".git", "info"), "exclude", "NOTES.md\n")
	refused("ignored changelog", "git ignores NOTES.md")
	if _, err := os.Stat(filepath.Join(dir, "NOTES.md")); err == nil {
		t.Error("an ignored changelog was written")
	}

	for _, bad := range []string{"package.json", BacklogPath, ProcessPath, (RequestLayout{}).RequestCardPath("GCD-9")} {
		setProcessValue(t, dir, "files.changelog", bad)
		refused("changelog "+bad, "release notes writes no such changelog")
	}
}

func TestChangelogPathMustBeAChangelog(t *testing.T) {
	it, _ := ProcessItemByKey("files.changelog")
	for v, want := range map[string]string{
		"CHANGELOG.md": "", "docs/changes.markdown": "", "HISTORY.MD": "",
		"package.json": "want a markdown file", ".github/workflows/ci.yml": "want a markdown file",
		BacklogPath: "for another purpose", SnapshotPath: "for another purpose", ProcessPath: "for another purpose",
		(RequestLayout{}).RequestCardPath("GCD-1"): "for another purpose",
	} {
		err := checkProcessValue(it, v)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", v, err, want)
		}
	}
}

func TestReleaseNotesWithItsOwnToolComparesVersions(t *testing.T) {
	s, _, dir := releaseProject(t)
	setProcessValue(t, dir, releaseNotesKey, "pnpm release:prepare")
	if _, err := releaseNotes(s, "v1.3.0"); err != nil {
		t.Fatal(err)
	}
	addRequests(t, s, Request{Key: "GCD-13", Status: RequestMerged})
	commitCard(t, dir, "GCD-13", "More.")
	for _, v := range []string{"1.3.0", "V1.3.0"} {
		if _, err := releaseNotes(s, v); err == nil || !strings.Contains(err.Error(), "v1.3.0 of demo-app was released on 2026-12-12") {
			t.Errorf("%s again: %v", v, err)
		}
	}
}

func TestSyncRequestsRefusals(t *testing.T) {
	s, _, dir := requestProject(t)
	ctx := context.Background()
	addRequests(t, s, Request{Key: "GCD-31", Status: RequestBacklog})
	run(t, dir, "switch", "-q", "-c", "chore/backlog")
	base := run(t, dir, "rev-parse", "HEAD")
	refused := func(what, want string) {
		t.Helper()
		before := recordJSON(t, s)
		status := run(t, dir, "status", "--porcelain")
		_, err := SyncRequests(ctx, s, "demo-app")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
		if recordJSON(t, s) != before || run(t, dir, "rev-parse", "HEAD") != base || run(t, dir, "status", "--porcelain") != status {
			t.Errorf("%s changed the record, the checkout or HEAD", what)
		}
	}
	card := filepath.Join(dir, (RequestLayout{}).RequestCardPath("GCD-31"))
	writeFile(t, dir, (RequestLayout{}).RequestCardPath("GCD-31"), cardText("GCD-31", "internal"))

	run(t, dir, "switch", "-q", "--detach", "HEAD")
	refused("detached HEAD", "detached HEAD")
	run(t, dir, "switch", "-q", "chore/backlog")

	finish := mainCheckoutRunner(t, s)
	refused("busy checkout", "in the main checkout of demo-app")
	finish()

	mergeHead := run(t, dir, "rev-parse", "--path-format=absolute", "--git-path", "MERGE_HEAD")
	writeFile(t, filepath.Dir(mergeHead), "MERGE_HEAD", base+"\n")
	refused("merge in progress", "a merge in progress")
	if err := os.Remove(mergeHead); err != nil {
		t.Fatal(err)
	}

	// A card already in the checkout is checked as a draft is.
	writeFile(t, dir, (RequestLayout{}).RequestCardPath("GCD-31"), cardText("GCD-35", "internal"))
	refused("card of another key", `the card `+(RequestLayout{}).RequestCardPath("GCD-31")+` names key "GCD-35", not GCD-31`)
	writeFile(t, dir, (RequestLayout{}).RequestCardPath("GCD-31"), cardText("GCD-31", "Write to lan@example.com."))
	refused("card with contact details", "looks like it holds personal contact details")
	if err := os.Remove(card); err != nil {
		t.Fatal(err)
	}

	// A draft is read from the runner's out folder only, never through a
	// link.
	tk := requestRunner(t, s, "GCD-31")
	elsewhere := filepath.Join(t.TempDir(), "GCD-31.md")
	writeFile(t, filepath.Dir(elsewhere), "GCD-31.md", cardText("GCD-31", "internal"))
	if _, err := s.Update(tk.ID, func(x *task.Task) error { x.Outputs = []string{elsewhere}; return nil }); err != nil {
		t.Fatal(err)
	}
	refused("draft outside the out folder", "request(s) GCD-31 in backlog or rejected have no card")
	outDir := filepath.Join(s.TaskDir(tk.ID), "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(outDir, "GCD-31.md")); err != nil {
		t.Fatal(err)
	}
	refused("draft through a link", "GCD-31.md is not a regular file")
	if _, err := os.Lstat(card); err == nil {
		t.Error("a refused sync copied a draft")
	}
}

func TestSyncRequestsRefusesAProjectThatIsNotLive(t *testing.T) {
	dir := newRepo(t)
	s := registered(t, dir)
	if _, err := SyncRequests(context.Background(), s, "demo-app"); err == nil || !strings.Contains(err.Error(), "is not a live project") {
		t.Errorf("sync of a project made by new: %v", err)
	}
}
