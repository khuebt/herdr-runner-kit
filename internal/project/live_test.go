package project

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

var adoptedAt = time.Date(2026, 12, 11, 4, 48, 0, 0, time.UTC)

// adoptRepo registers a repository as demo-app, a solo project whose
// process standard records every value but branch.base, with origin's
// HEAD on main. The files of its checklist are not committed yet.
func adoptRepo(t *testing.T) (*state.Store, string) {
	t.Helper()
	dir := newRepo(t)
	s := registered(t, dir)
	data, err := RenderProcess(processValues(TeamSolo, []string{baseBranchKey}))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ProcessPath, string(data))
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

// recordJSON is the kit's record file of demo-app, to tell whether a
// refused command changed it.
func recordJSON(t *testing.T, s *state.Store) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.ProjectDir("demo-app"), "record.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestAdoptFinish(t *testing.T) {
	s, dir := adoptRepo(t)
	ctx := context.Background()

	// Before the files are there, the checklist reads them as missing, not
	// as files a scaffold milestone writes.
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "files.agents") || !strings.Contains(err.Error(), "misses") {
		t.Fatalf("finish with checklist files missing: %v", err)
	}
	commitChecklistFiles(t, dir, TeamSolo)

	// A milestone in progress would be left orphaned.
	setMilestones := func(ms ...Milestone) {
		t.Helper()
		if _, err := Update(s, "demo-app", func(r *Record) error { r.Milestones = ms; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	setMilestones(Milestone{ID: "M1", Title: "Lists", Status: MilestoneInProgress}, Milestone{ID: "M2", Title: "Reports", Status: MilestonePlanned})
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "milestone M1 of demo-app is in progress") ||
		!strings.Contains(err.Error(), "planned ones stay in the record without being run") {
		t.Fatalf("finish with a milestone in progress: %v", err)
	}
	setMilestones(Milestone{ID: "M1", Title: "Lists", Status: MilestonePlanned})

	// A runner of a stage a live project refuses must end first.
	for _, stage := range []string{"spec", "change", GraduateStage} {
		tk := &task.Task{
			Kind: "report", Agent: "claude", Title: stage, Owner: task.ProjectOwner("demo-app"), Project: "demo-app",
			Stage: stage, Gate: task.GateAuto, Status: task.Running, UseWorktree: true,
		}
		if err := s.Create(tk); err != nil {
			t.Fatal(err)
		}
		if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "runner "+tk.ID+" (stage "+stage+")") {
			t.Fatalf("finish with a %s runner at work: %v", stage, err)
		}
		if _, err := s.Update(tk.ID, func(x *task.Task) error { x.Status, x.FinishedAt = task.Stopped, adoptedAt; return nil }); err != nil {
			t.Fatal(err)
		}
	}

	// The checkout is on main, the base branch origin's HEAD names, then
	// on a detached HEAD; neither takes the commit.
	before := recordJSON(t, s)
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "on the base branch main") ||
		!strings.Contains(err.Error(), "git -C "+dir+" switch -c <branch>") || !strings.Contains(err.Error(), "branch.pattern says") {
		t.Fatalf("finish on the base branch: %v", err)
	}
	run(t, dir, "switch", "-q", "--detach", "HEAD")
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "detached HEAD") || !strings.Contains(err.Error(), "switch -c <branch>") {
		t.Fatalf("finish on a detached HEAD: %v", err)
	}
	if recordJSON(t, s) != before {
		t.Fatal("a refused finish changed the record")
	}

	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	head := run(t, dir, "rev-parse", "HEAD")
	d, err := adoptFinish(s)
	if err != nil {
		t.Fatal(err)
	}
	rec := load(t, s)
	if !rec.Live() || rec.Adoption.Commit != head || !rec.Adoption.At.Equal(adoptedAt) || d.Commit != head || rec.Pending != 0 ||
		d.Retried || strings.Join(d.Planned, ",") != "M1" {
		t.Fatalf("finished: %+v, record %+v %+v", d, rec, rec.Adoption)
	}
	if d.Snapshot == "" || run(t, dir, "rev-parse", "HEAD") != d.Snapshot {
		t.Fatalf("records not committed: %+v", d)
	}
	if msg := run(t, dir, "log", "-1", "--format=%s"); msg != "docs(project): adopt as a live project" {
		t.Errorf("commit message %q", msg)
	}
	body := run(t, dir, "show", "HEAD:"+SnapshotPath)
	snap, err := ParseSnapshot([]byte(body))
	if err != nil || !snap.Live() || snap.Adoption.Commit != head {
		t.Fatalf("committed snapshot: %+v %v", snap, err)
	}
	if !strings.Contains(body, "- Mode: live, adopted at "+head[:12]+" on 2026-12-11\n") || strings.Contains(body, "gate:") || strings.Contains(body, "- Milestone:") {
		t.Errorf("snapshot body of a live project:\n%s", body)
	}
	if last := rec.Decisions[len(rec.Decisions)-1].Text; !strings.Contains(last, "adopted as a live project at "+head[:12]) ||
		!strings.Contains(last, "planned milestones M1 stay in the record and are not run") {
		t.Errorf("decision: %q", last)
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

func TestAdoptFinishRetriesTheRecordsCommit(t *testing.T) {
	s, dir := adoptRepo(t)
	commitChecklistFiles(t, dir, TeamSolo)
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	head := run(t, dir, "rev-parse", "HEAD")
	CommitHook = func() error { return errors.New("the hook failed the commit") }
	_, err := adoptFinish(s)
	CommitHook = nil
	if err == nil || !strings.Contains(err.Error(), "not committed") || !strings.Contains(err.Error(), "hrk project adopt finish demo-app again") {
		t.Fatalf("finish with a failing commit: %v", err)
	}
	if rec := load(t, s); !rec.Live() || rec.Pending == 0 || run(t, dir, "rev-parse", "HEAD") != head {
		t.Fatalf("after the failed commit: %+v", rec)
	}
	d, err := adoptFinish(s)
	if err != nil || !d.Retried || d.Snapshot == "" || d.Commit != head {
		t.Fatalf("retry: %+v %v", d, err)
	}
	if snap, err := ParseSnapshot([]byte(run(t, dir, "show", "HEAD:"+SnapshotPath))); err != nil || !snap.Live() {
		t.Fatalf("snapshot after the retry: %+v %v", snap, err)
	}
	// A record change made since goes in with the next retry too.
	addDecision(t, s, "use SQLite")
	if d, err := adoptFinish(s); err != nil || !d.Retried || d.Snapshot == "" || load(t, s).Pending != 0 {
		t.Fatalf("finish with a change pending: %+v %v", d, err)
	}
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "already a live project") {
		t.Fatalf("finish with nothing left to commit: %v", err)
	}
}

func TestAdoptFinishNeedsARepositoryWithACommit(t *testing.T) {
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
	if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "is not a git repository") {
		t.Fatalf("finish in a folder that is not a repository: %v", err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "is gone") {
		t.Fatalf("finish with the folder gone: %v", err)
	}
}

// liveProject is adoptRepo adopted on a branch, merged into main, and
// back on main.
func liveProject(t *testing.T) (*state.Store, string) {
	t.Helper()
	s, dir := adoptRepo(t)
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
	refused := func(what, want string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "switch -c <branch>") {
			t.Errorf("%s: %v", what, err)
		}
	}
	before := run(t, dir, "rev-parse", "HEAD")
	_, err := SetProcess(ctx, s, "demo-app", map[string]string{"hooks": "none"})
	refused("process set on the base branch", "on the base branch main", err)
	_, err = ApplyHandbook(ctx, s, "demo-app", false)
	refused("handbook apply on the base branch", "on the base branch main", err)
	addDecision(t, s, "use SQLite")
	_, err = Commit(ctx, s, "demo-app", "docs(project): records")
	refused("records commit on the base branch", "on the base branch main", err)
	run(t, dir, "switch", "-q", "--detach", "HEAD")
	_, err = SetProcess(ctx, s, "demo-app", map[string]string{"hooks": "none"})
	refused("process set on a detached HEAD", "detached HEAD", err)
	_, err = Commit(ctx, s, "demo-app", "docs(project): records")
	refused("records commit on a detached HEAD", "detached HEAD", err)
	run(t, dir, "switch", "-q", "main")
	if after := run(t, dir, "rev-parse", "HEAD"); after != before {
		t.Fatalf("a commit landed on the base branch: %s", run(t, dir, "log", "-3", "--oneline"))
	}
	if _, err := ApplyHandbook(ctx, s, "demo-app", true); err != nil {
		t.Errorf("a dry run writes nothing, so it runs on the base branch: %v", err)
	}

	// On a branch the same commit points work; branch.base then moves the
	// base to develop.
	run(t, dir, "branch", "develop")
	run(t, dir, "switch", "-q", "-c", "chore/process")
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{baseBranchKey: "develop"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Commit(ctx, s, "demo-app", "docs(project): records"); err != nil {
		t.Fatal(err)
	}
	if base, err := LiveBase(ctx, dir); err != nil || base != "develop" {
		t.Fatalf("base = %q %v", base, err)
	}
	run(t, dir, "switch", "-q", "develop")
	run(t, dir, "merge", "-q", "--ff-only", "chore/process")
	_, err = SetProcess(ctx, s, "demo-app", map[string]string{"hooks": "none"})
	refused("process set on branch.base", "on the base branch develop", err)
	// Setting branch.base checks the value being recorded, so a wrong one
	// can be put right from the branch the old one named.
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{baseBranchKey: "main"}); err != nil {
		t.Errorf("move branch.base off the current branch: %v", err)
	}
}

func TestLiveBaseRefusesABranchBaseItCannotUse(t *testing.T) {
	s, dir := liveProject(t)
	ctx := context.Background()
	run(t, dir, "switch", "-q", "-c", "work")
	long := "release/2026-q4-customer-facing-hotfix-branch"
	run(t, dir, "branch", long)
	for _, c := range []struct{ value, want string }{
		{"refs/heads/main", "not a local branch name"},
		{"origin/main", "not a local branch name"},
		{"remotes/origin/main", "not a local branch name"},
		{"`main`", "not a local branch name"},
		{"main develop", "not a local branch name"},
		{"main..x", "not a local branch name"},
		{"upstream/main", "names upstream/main, which is not a local branch"},
		{"develop", "names develop, which is not a local branch"},
	} {
		values := processValues(TeamSolo, nil)
		values[baseBranchKey] = c.value
		err := checkLiveBaseWith(ctx, dir, load(t, s), values)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "process set --project demo-app branch.base=<branch>") {
			t.Errorf("branch.base %q: %v", c.value, err)
		}
		if _, err := SetProcess(ctx, s, "demo-app", map[string]string{baseBranchKey: c.value}); err == nil {
			t.Errorf("process set recorded branch.base %q", c.value)
		}
	}
	// A long name of a branch that exists is the base, read in full.
	values := processValues(TeamSolo, nil)
	values[baseBranchKey] = "  " + long + " "
	run(t, dir, "switch", "-q", long)
	if err := checkLiveBaseWith(ctx, dir, load(t, s), values); err == nil || !strings.Contains(err.Error(), "on the base branch "+long+",") {
		t.Errorf("on a long base branch: %v", err)
	}
}

func TestLiveProjectWithoutBaseCommits(t *testing.T) {
	s, dir := liveProject(t)
	ctx := context.Background()
	run(t, dir, "switch", "-q", "-c", "chore/no-base")
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{baseBranchKey: ""}); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
	if base, err := LiveBase(ctx, dir); err != nil || base != "" {
		t.Fatalf("base = %q %v", base, err)
	}
	run(t, dir, "switch", "-q", "main")
	run(t, dir, "merge", "-q", "--ff-only", "chore/no-base")
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{"hooks": "none"}); err != nil {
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
		err := CheckRequires(ctx, t.TempDir(), rec, mustStage(t, name))
		if err == nil || !strings.Contains(err.Error(), "demo-app is a live project") || !strings.Contains(err.Error(), "later release") ||
			!strings.Contains(err.Error(), "hrk spawn --project demo-app --stdin") {
			t.Errorf("stage %s on a live project: %v", name, err)
		}
		if !LiveRefusedStage(name) {
			t.Errorf("stage %s is refused on a live project, but finish does not wait for its runner", name)
		}
	}
	if err := CheckRequires(ctx, t.TempDir(), NewRecord("demo-app"), mustStage(t, "intake")); err != nil {
		t.Errorf("intake of a project not live: %v", err)
	}
}

func TestLiveProjectRefusesGatesMilestonesAndGraduation(t *testing.T) {
	s, dir := liveProject(t)
	ctx := context.Background()
	run(t, dir, "switch", "-q", "-c", "chore/work")
	commitSpec(t, dir, 1, "lite")
	if _, err := Update(s, "demo-app", func(r *Record) error {
		r.Milestones = []Milestone{{ID: "M0", Title: "Scaffold", Status: MilestonePlanned}, {ID: "M1", Title: "Lists", Status: MilestonePlanned}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p, err := s.ProjectByName("demo-app")
	if err != nil {
		t.Fatal(err)
	}
	rec := load(t, s)
	before, head := recordJSON(t, s), run(t, dir, "rev-parse", "HEAD")
	refused := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "demo-app is a live project: "+what+" does not apply to it") ||
			!strings.Contains(err.Error(), "hrk spawn --project demo-app --stdin") {
			t.Errorf("%s on a live project: %v", what, err)
		}
	}
	for _, outcome := range []string{"approve", "changes", "reject"} {
		_, err := decide(s, GateSpec, outcome, func(o *DecideOptions) { o.Note = "why" })
		refused("a gate outcome ("+outcome+" spec)", err)
	}
	for _, id := range []string{"M0", "M1"} {
		_, _, err := StartMilestone(ctx, s, p, id, nil, adoptedAt)
		refused("milestone start", err)
	}
	refused("milestone chain", CheckChainable(rec, "demo-app", "M1", nil))
	_, _, err = Reclose(rec, "demo-app", "M1", nil, func(b string) string { return b })
	refused("milestone close", err)
	_, err = FinishMilestone(ctx, s, p, "M1", nil, FinishOptions{Now: adoptedAt})
	refused("milestone done", err)
	_, err = ReopenMilestone(ctx, s, p, "M1", "a bug", adoptedAt)
	refused("milestone reopen", err)
	_, err = PlanGraduation(ctx, s, p, GraduateOptions{})
	refused("graduation", err)
	_, err = Graduate(ctx, s, p, GraduateOptions{Now: adoptedAt})
	refused("graduation", err)
	if recordJSON(t, s) != before || run(t, dir, "rev-parse", "HEAD") != head {
		t.Fatal("a refused command changed the record or the repository")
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
