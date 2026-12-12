package project

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func render(t *testing.T, rec Record, path string) string {
	t.Helper()
	data, err := Render(rec, path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRenderSnapshot(t *testing.T) {
	got := render(t, fullRecord(), SnapshotPath)
	_, body, _ := strings.Cut(strings.TrimPrefix(got, "---\n"), "\n---\n")
	want := "\n" + header + `
# demo-app

- Type: ui
- Track: lite
- Reference: ../reference-app
- Spec gate: approved v2 by Lan on 2026-10-14
- Pack gate: waived on 2026-10-14
- Re-approval needed: scope grew
- Milestone: M1 Reading lists (in-progress)
- Graduated: 2026-10-14 v0.3.0

## Change requests

- CR-1 [open] Export to CSV (scope, blocking, M1), see handbook/product/changes/CR-1-export-to-csv.md

## Dependencies

- D1 [waiting] Mail API key, owner ops, needed by M1; workaround: log mails

See [roadmap](roadmap.md), [decisions](decisions.md) and [backlog](backlog.md).
`
	if body != want {
		t.Errorf("body:\n%s\nwant:\n%s", body, want)
	}
	if !strings.HasPrefix(got, "---\nmanifestVersion: 10\nname: demo-app\n") {
		t.Errorf("front matter:\n%s", got)
	}
}

func TestRenderDecisionsBacklogRoadmap(t *testing.T) {
	rec := fullRecord()
	rec.Decisions[0].Text = "project\ncreated  here"
	if got, want := render(t, rec, DecisionsPath), header+"\n# Decisions\n\n- 2026-10-14: project created here\n"; got != want {
		t.Errorf("decisions:\n%s", got)
	}
	wantBacklog := header + `
# Backlog

- B1 [moved] Dark mode (to M2)
`
	if got := render(t, rec, BacklogPath); got != wantBacklog {
		t.Errorf("backlog:\n%s", got)
	}
	if _, body, _ := strings.Cut(render(t, rec, SnapshotPath), "\n---\n"); strings.Contains(body, "team vault") {
		t.Error("the snapshot's summary names where a secret is kept")
	}
	wantRoadmap := header + `
# Roadmap

## M1 Reading lists

- Status: in-progress
- Planned: 2026-10-14
- Started: 2026-10-14
- Branch: release/M1

Features:

- F1 Add a list
- F2 Share a list (after F1)
`
	if got := render(t, rec, RoadmapPath); got != wantRoadmap {
		t.Errorf("roadmap:\n%s", got)
	}
}

func TestRenderEmptyRecord(t *testing.T) {
	rec := NewRecord("demo-app")
	for path, want := range map[string]string{
		DecisionsPath: "None yet.",
		BacklogPath:   "Empty.",
		RoadmapPath:   "No milestones yet.",
		SnapshotPath:  "- Spec gate: open\n- Pack gate: open\n",
	} {
		if got := render(t, rec, path); !strings.Contains(got, want) || !strings.Contains(got, header) {
			t.Errorf("%s:\n%s", path, got)
		}
	}
	if _, err := Render(rec, "README.md"); err == nil {
		t.Error("rendered a file the kit does not own")
	}
}

func TestHandRenderDifferences(t *testing.T) {
	rec := fullRecord()
	snapshot := strings.Replace(render(t, rec, SnapshotPath), header, "Handwritten summary.\n", 1)
	for _, c := range []struct {
		path, body string
		want       []string
	}{
		{SnapshotPath, snapshot, nil},
		{SnapshotPath, "# Project summary only", []string{"expected project record YAML front matter"}},
		{SnapshotPath, strings.Replace(snapshot, "v0.{N}.0", "release-{N}", 1), []string{"project record in front matter differs"}},
		{DecisionsPath, "We decided:\n" + rec.Decisions[0].Text, nil},
		{DecisionsPath, "# Decisions", []string{"missing decision 1 (2026-10-14)"}},
		{BacklogPath, "# Ideas\n- [B1] Dark mode.", nil},
		{BacklogPath, "# Ideas\n- B10", []string{"missing backlog item B1"}},
		{RoadmapPath, "# Roadmap\n- **M1**", nil},
	} {
		if got := handDifferences(rec, c.path, []byte(c.body)); !slices.Equal(got, c.want) {
			t.Errorf("hand check %s: %v, want %v", c.path, got, c.want)
		}
	}
}

func TestRenderKeepsLocalPathsAndSecretsOut(t *testing.T) {
	isolateGit(t)
	withRemote := filepath.Join(t.TempDir(), "with-remote")
	plain := filepath.Join(t.TempDir(), "plain-repo")
	for _, dir := range []string{withRemote, plain} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		run(t, dir, "init", "-q", "-b", "main")
	}
	run(t, withRemote, "remote", "add", "origin", "https://user:fake-token-123@example.com/team/with-remote.git")

	for _, tc := range []struct{ ref, want string }{
		{plain, "plain-repo"},
		{withRemote, "https://example.com/team/with-remote.git"},
		{"https://user:fake-token-123@example.com/team/ref.git", "https://example.com/team/ref.git"},
		{"https://fake-token-123@example.com/team/ref.git", "https://example.com/team/ref.git"},
		{"git@example.com:team/ref.git", "git@example.com:team/ref.git"},
		{filepath.Join(t.TempDir(), "gone"), "gone"},
		{"reading-app", "reading-app"},
	} {
		rec := fullRecord()
		rec.ReferenceRepo = tc.ref
		got := render(t, rec, SnapshotPath)
		if !strings.Contains(got, "- Reference: "+tc.want+"\n") || !strings.Contains(got, "referenceRepo: "+tc.want+"\n") {
			t.Errorf("reference %q: want %q in\n%s", tc.ref, tc.want, got)
		}
		leaks := []string{"fake-token-123", "user:"}
		if filepath.IsAbs(tc.ref) {
			leaks = append(leaks, filepath.Dir(tc.ref))
		}
		for _, leak := range leaks {
			if strings.Contains(got, leak) {
				t.Errorf("reference %q leaks %q:\n%s", tc.ref, leak, got)
			}
		}
		if rec.ReferenceRepo != tc.ref {
			t.Errorf("render changed the record's reference to %q", rec.ReferenceRepo)
		}
	}
}
