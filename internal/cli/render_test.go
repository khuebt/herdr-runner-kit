package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/project"
)

func TestProjectRenderCheck(t *testing.T) {
	r, p := approvedRunner(t)
	stateDir := r.Store.Dir()
	t.Setenv("HRK_STATE_DIR", stateDir)
	t.Setenv("HRK_TASK", "")
	t.Chdir(p.Path)
	check := func() (string, error) { return runCLI("project", "render", "--check", p.Name) }
	if out, err := check(); err != nil || !strings.Contains(out, "record files are up to date") {
		t.Fatalf("clean default render: %s %v", out, err)
	}
	if out, err := runCLI("project", "process", "set", "render.roadmap=hand", "render.backlog=off"); err != nil {
		t.Fatalf("process set: %s %v", out, err)
	}
	if out, err := check(); err == nil || !strings.HasPrefix(out, "the record holds 1 change(s) not yet committed\n"+project.SnapshotPath+": ") {
		t.Fatalf("render check of pending changes: %s %v", out, err)
	}
	if _, err := project.Update(r.Store, p.Name, func(rec *project.Record) error {
		rec.Milestones[0].Status = project.MilestoneDone
		rec.Milestones[0].Patches = []string{"v0.0.1"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := project.Commit(t.Context(), r.Store, p.Name, "docs: record changes"); err != nil {
		t.Fatal(err)
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, decisions := read(project.SnapshotPath), read(project.DecisionsPath)
	write(project.SnapshotPath, append(bytes.Clone(snapshot), []byte("stale content\n")...))
	if err := os.Remove(project.DecisionsPath); err != nil {
		t.Fatal(err)
	}
	write(project.RoadmapPath, []byte("# Roadmap\n- M0 shipped v0.0.10.\n- M10 is planned.\n"))
	write(project.BacklogPath, []byte("# Backlog outside the comparison\n"))
	gitIn(t, p.Path, "add", project.RoadmapPath)
	if err := os.Chmod(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	head := gitIn(t, p.Path, "rev-parse", "HEAD")
	before := make(map[string][]byte)
	for _, path := range []string{
		project.SnapshotPath, project.RoadmapPath, project.BacklogPath, ".git/index",
		filepath.Join(stateDir, "projects.json"), filepath.Join(r.Store.ProjectDir(p.Name), "record.json"),
	} {
		before[path] = read(path)
	}
	out, err := check()
	if err == nil || !strings.Contains(err.Error(), "found 4 record file difference(s)") {
		t.Fatalf("render check of drift: %s %v", out, err)
	}
	for _, want := range []string{
		project.SnapshotPath + ": content differs from the project record starting at line ",
		project.DecisionsPath + ": file is missing", project.RoadmapPath + ": missing milestone M1\n",
		project.RoadmapPath + ": missing patch v0.0.1 for milestone M0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("render check lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, project.BacklogPath) {
		t.Errorf("compared an off file: %s", out)
	}
	for path, want := range before {
		if !bytes.Equal(read(path), want) {
			t.Errorf("render check wrote %s", path)
		}
	}
	if info, err := os.Stat(stateDir); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("render check changed state directory permissions: %v %v", info, err)
	}
	if _, err := os.Stat(project.DecisionsPath); !os.IsNotExist(err) || gitIn(t, p.Path, "rev-parse", "HEAD") != head {
		t.Fatalf("render check created a file or commit: %v", err)
	}

	write(project.SnapshotPath, snapshot)
	write(project.RoadmapPath, []byte("# Roadmap\n- M0 shipped v0.0.1.\n- M1 is planned.\n"))
	write(project.DecisionsPath, []byte("# Decisions without a marker\n"))
	if out, err := check(); err == nil || !strings.Contains(out, project.DecisionsPath+": missing generated marker") {
		t.Fatalf("render check of an unmarked kit file: %s %v", out, err)
	}
	write(project.DecisionsPath, decisions)
	if out, err := runCLI("project", "render", "--check"); err != nil || !strings.Contains(out, "record files are up to date") {
		t.Fatalf("clean mixed ownership: %s %v", out, err)
	}
}

func TestProjectRenderCheckDoesNotCreateState(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")
	t.Setenv("HRK_STATE_DIR", dir)
	if _, err := runCLI("project", "render", "--check"); err == nil || !strings.Contains(err.Error(), "no project is registered") {
		t.Fatalf("render check without a registration: %v", err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("render check created the state directory: %v", err)
	}
}

func TestProjectRequestSyncRespectsBacklogOwnership(t *testing.T) {
	r, dir := liveRunner(t)
	args := []string{"project", "process", "set", "--project", "demo-app"}
	if _, err := runCLI(append(args, "files.requests=tickets")...); err != nil {
		t.Fatal(err)
	}
	const hand = "<!-- Generated from the project record. Do not edit by hand. -->\n\n# Team backlog\n\n- GCD-25\n- GCD-26\n- GCD-27\n"
	for _, tc := range []struct{ owner, key string }{{"kit", "GCD-25"}, {"hand", "GCD-26"}, {"off", "GCD-27"}} {
		t.Run(tc.owner, func(t *testing.T) {
			if tc.owner != "kit" {
				if _, err := runCLI(append(args, "render.backlog="+tc.owner)...); err != nil {
					t.Fatal(err)
				}
			}
			if tc.owner == "hand" {
				commitFiles(t, dir, map[string]string{project.BacklogPath: hand})
			}

			draftedRequest(t, r, tc.key, nil, "class -> small", "route -> fix")
			if _, err := runCLI("project", "request", "set", tc.key, "backlog", "--project", "demo-app"); err != nil {
				t.Fatal(err)
			}
			if _, err := runCLI("project", "request", "sync", "--project", "demo-app"); err != nil {
				t.Fatal(err)
			}
			backlog := gitIn(t, dir, "show", "HEAD:"+project.BacklogPath)
			if tc.owner == "kit" {
				if !strings.Contains(backlog, "[GCD-25](../../tickets/GCD-25.md)") {
					t.Errorf("kit-owned backlog did not link to the configured card: %s", backlog)
				}
			} else if backlog != strings.TrimSpace(hand) {
				t.Errorf("sync rewrote the %s backlog: %s", tc.owner, backlog)
			}
			card := gitIn(t, dir, "show", "HEAD:tickets/"+tc.key+".md")
			if !strings.Contains(card, "key: "+tc.key) {
				t.Errorf("wrong card: %s", card)
			}
			if out, err := runCLI("project", "render", "--check", "demo-app"); err != nil || !strings.Contains(out, "record files are up to date") {
				t.Errorf("render check: %s %v", out, err)
			}
		})
	}
}
