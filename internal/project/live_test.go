package project

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

var adoptedAt = time.Date(2026, 12, 11, 4, 48, 0, 0, time.UTC)

// liveRepo registers a repository as demo-app, a solo project whose
// process standard records every value, with origin's HEAD on main. The
// files of its checklist are not committed yet.
func liveRepo(t *testing.T) (*state.Store, string) {
	t.Helper()
	dir := newRepo(t)
	s := registered(t, dir)
	writeFile(t, dir, ProcessPath, completeProcess(TeamSolo))
	run(t, dir, "add", ProcessPath)
	run(t, dir, "commit", "-q", "-m", "docs: process")
	run(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	run(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	return s, dir
}

// commitChecklistFiles commits a file at the first usual path of every
// file item of team's checklist.
func commitChecklistFiles(t *testing.T, dir, team string) {
	t.Helper()
	for _, it := range Checklist {
		if it.Kind != KindFile || it.Level(team) == "" {
			continue
		}
		rel := it.Paths[0]
		if !strings.HasSuffix(rel, ".md") && !strings.Contains(rel, "CODEOWNERS") {
			rel += "/README.md" // a folder item
		}
		writeFile(t, dir, rel, "# "+it.Title+"\n")
		run(t, dir, "add", rel)
	}
	run(t, dir, "commit", "-q", "-m", "docs: checklist files")
}

func adoptFinish(s *state.Store) (AdoptFinished, error) {
	return AdoptFinish(context.Background(), s, "demo-app", adoptedAt)
}

func TestAdoptFinish(t *testing.T) {
	s, dir := liveRepo(t)
	ctx := context.Background()

	// Before the files are there, the checklist reads them as missing, not
	// as files a scaffold milestone writes.
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "files.agents") || !strings.Contains(err.Error(), "misses") {
		t.Fatalf("finish with checklist files missing: %v", err)
	}
	commitChecklistFiles(t, dir, TeamSolo)

	// A milestone in progress or a live discovery runner would be left orphaned.
	if _, err := Update(s, "demo-app", func(r *Record) error {
		r.Milestones = []Milestone{{ID: "M1", Title: "Lists", Status: MilestoneInProgress}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "milestone M1 of demo-app is in progress") {
		t.Fatalf("finish with a milestone in progress: %v", err)
	}
	if _, err := Update(s, "demo-app", func(r *Record) error { r.Milestones = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	spec := &task.Task{
		Kind: "report", Agent: "claude", Title: "spec", Owner: task.ProjectOwner("demo-app"), Project: "demo-app",
		Stage: "spec", Gate: task.GateAuto, Status: task.Running,
	}
	if err := s.Create(spec); err != nil {
		t.Fatal(err)
	}
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "discovery runner "+spec.ID) {
		t.Fatalf("finish with a discovery runner at work: %v", err)
	}
	if _, err := s.Update(spec.ID, func(tk *task.Task) error { tk.Status, tk.FinishedAt = task.Stopped, adoptedAt; return nil }); err != nil {
		t.Fatal(err)
	}

	// The checkout is on main, the base branch origin's HEAD names.
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "on the base branch main") ||
		!strings.Contains(err.Error(), "git -C "+dir+" switch -c <branch>") || !strings.Contains(err.Error(), "feat/ABC-<n>-<slug>") {
		t.Fatalf("finish on the base branch: %v", err)
	}
	if load(t, s).Live() {
		t.Fatal("a refused finish recorded the live mode")
	}

	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	head := run(t, dir, "rev-parse", "HEAD")
	d, err := adoptFinish(s)
	if err != nil {
		t.Fatal(err)
	}
	rec := load(t, s)
	if !rec.Live() || rec.Adoption.Commit != head || !rec.Adoption.At.Equal(adoptedAt) || d.Commit != head || rec.Pending != 0 {
		t.Fatalf("finished: %+v, record %+v %+v", d, rec, rec.Adoption)
	}
	if d.Snapshot == "" || run(t, dir, "rev-parse", "HEAD") != d.Snapshot {
		t.Fatalf("records not committed: %+v", d)
	}
	if msg := run(t, dir, "log", "-1", "--format=%s"); msg != "docs(project): adopt as a live project" {
		t.Errorf("commit message %q", msg)
	}
	snap, err := ParseSnapshot([]byte(run(t, dir, "show", "HEAD:"+SnapshotPath)))
	if err != nil || !snap.Live() || snap.Adoption.Commit != head {
		t.Fatalf("committed snapshot: %+v %v", snap, err)
	}
	if !strings.Contains(rec.Decisions[len(rec.Decisions)-1].Text, "adopted as a live project at "+head[:12]) {
		t.Errorf("decisions: %+v", rec.Decisions)
	}
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "already a live project") {
		t.Fatalf("finish twice: %v", err)
	}

	// A registration elsewhere takes the live mode from the snapshot.
	_, again, err := Register(ctx, openStore(t), dir, "", "", "")
	if err != nil || !again.Live() || again.Adoption.Commit != head {
		t.Fatalf("register a live project: %+v %v", again, err)
	}
}

func TestAdoptFinishWithoutCommit(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	run(t, dir, "init", "-q", "-b", "main")
	s := openStore(t)
	if _, _, err := Register(context.Background(), s, dir, "demo-app", "", TeamSolo); err != nil {
		t.Fatal(err)
	}
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "has no commit yet") {
		t.Fatalf("finish without a commit: %v", err)
	}
}

// liveProject is liveRepo adopted on a branch, then back on main.
func liveProject(t *testing.T) (*state.Store, string) {
	t.Helper()
	s, dir := liveRepo(t)
	commitChecklistFiles(t, dir, TeamSolo)
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	if _, err := adoptFinish(s); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "switch", "-q", "main")
	run(t, dir, "merge", "-q", "--ff-only", "chore/adopt")
	return s, dir
}

func TestLiveProjectCommitPointsRefuseTheBaseBranch(t *testing.T) {
	s, dir := liveProject(t)
	ctx := context.Background()
	onBase := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "on the base branch main") || !strings.Contains(err.Error(), "switch -c <branch>") {
			t.Errorf("%s on the base branch: %v", what, err)
		}
	}
	before := run(t, dir, "rev-parse", "HEAD")
	_, err := SetProcess(ctx, s, "demo-app", map[string]string{"hooks": "none"})
	onBase("process set", err)
	_, err = ApplyHandbook(ctx, s, "demo-app", false)
	onBase("handbook apply", err)
	addDecision(t, s, "use SQLite")
	_, err = Commit(ctx, s, "demo-app", "docs(project): records")
	onBase("records commit", err)
	if after := run(t, dir, "rev-parse", "HEAD"); after != before {
		t.Fatalf("a commit landed on the base branch: %s", run(t, dir, "log", "-3", "--oneline"))
	}
	if _, err := ApplyHandbook(ctx, s, "demo-app", true); err != nil {
		t.Errorf("a dry run writes nothing, so it runs on the base branch: %v", err)
	}

	// On a branch the same commit points work; branch.base then moves the
	// base to develop.
	run(t, dir, "switch", "-q", "-c", "chore/process")
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{"branch.base": "origin/develop"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Commit(ctx, s, "demo-app", "docs(project): records"); err != nil {
		t.Fatal(err)
	}
	if base, err := LiveBase(ctx, dir); err != nil || base != "develop" {
		t.Fatalf("base = %q %v", base, err)
	}
	run(t, dir, "switch", "-q", "-c", "develop")
	_, err = SetProcess(ctx, s, "demo-app", map[string]string{"hooks": "none"})
	if err == nil || !strings.Contains(err.Error(), "on the base branch develop") {
		t.Errorf("process set on branch.base: %v", err)
	}
	run(t, dir, "switch", "-q", "main")
	run(t, dir, "merge", "-q", "--ff-only", "develop")
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{"hooks": "none"}); err != nil {
		t.Errorf("process set on main once branch.base names develop: %v", err)
	}
}

func TestLiveProjectWithoutBaseCommits(t *testing.T) {
	s, dir := liveProject(t)
	run(t, dir, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
	if base, err := LiveBase(context.Background(), dir); err != nil || base != "" {
		t.Fatalf("base = %q %v", base, err)
	}
	if _, err := SetProcess(context.Background(), s, "demo-app", map[string]string{"hooks": "none"}); err != nil {
		t.Errorf("a repository with no known base branch: %v", err)
	}
}

func TestLiveProjectCheckReportsScaffoldFilesAsMissing(t *testing.T) {
	s, dir := liveProject(t)
	ctx := context.Background()
	run(t, dir, "switch", "-q", "-c", "chore/drop")
	run(t, dir, "rm", "-q", "AGENTS.md")
	run(t, dir, "commit", "-q", "-m", "drop the agent rules")
	c, err := CheckProcess(ctx, dir, load(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Pending) != 0 || len(c.Required()) != 1 || c.Required()[0].Item.Key != "files.agents" {
		t.Fatalf("check of a live project: %+v", c)
	}
	text := strings.Join(c.Lines(), "\n")
	if strings.Contains(text, ScaffoldMilestone) || strings.Contains(c.Summary(), ScaffoldMilestone) {
		t.Errorf("a live project's check names the scaffold milestone:\n%s\n%s", c.Summary(), text)
	}
	if err := RequireProcess(ctx, dir, load(t, s)); err == nil || !strings.Contains(err.Error(), "files.agents") {
		t.Errorf("require: %v", err)
	}
}

func TestLiveProjectRefusesProjectRunStages(t *testing.T) {
	rec := NewRecord("demo-app")
	rec.Mode, rec.Adoption = ModeLive, &Adoption{Commit: "abc123", At: adoptedAt}
	ctx := context.Background()
	for _, name := range StageNames() {
		st, err := LoadStage(name)
		if err != nil {
			t.Fatal(err)
		}
		err = CheckRequires(ctx, t.TempDir(), rec, st)
		if err == nil || !strings.Contains(err.Error(), "demo-app is a live project") || !strings.Contains(err.Error(), "later release") ||
			!strings.Contains(err.Error(), "hrk spawn --project demo-app --stdin") {
			t.Errorf("stage %s on a live project: %v", name, err)
		}
	}
	feature, err := LoadStage("feature")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckRequires(ctx, t.TempDir(), rec, feature); err != nil {
		t.Errorf("a milestone stage behind the pack gate: %v", err)
	}
	if err := CheckRequires(ctx, t.TempDir(), NewRecord("demo-app"), mustStage(t, "intake")); err != nil {
		t.Errorf("intake of a project not live: %v", err)
	}
}

func mustStage(t *testing.T, name string) Stage {
	t.Helper()
	st, err := LoadStage(name)
	if err != nil {
		t.Fatal(err)
	}
	return st
}
