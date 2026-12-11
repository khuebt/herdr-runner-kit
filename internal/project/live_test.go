package project

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
// file item of team's checklist, the adoption baseline adopt finish
// waits for and branch.base main, which an adoption records rather than
// guesses.
func commitChecklistFiles(t *testing.T, dir, team string) {
	t.Helper()
	recordBase(t, dir)
	writeFile(t, dir, AdoptionPath, baselineDoc(t, dir))
	run(t, dir, "add", AdoptionPath)
	for _, rel := range reviewedFiles {
		writeFile(t, dir, rel, "x\n")
		run(t, dir, "add", rel)
	}
	for _, it := range Checklist {
		if it.Kind != KindFile || it.Level(team) == "" {
			continue
		}
		rel := it.Paths[0]
		if !strings.HasSuffix(rel, ".md") && !strings.Contains(rel, "CODEOWNERS") {
			rel += "/README.md" // a folder item
		}
		text := "# " + it.Title + "\n"
		if slices.Contains(RenderedPaths, rel) {
			text = header + text // a file of the kit's, which the records commit renders again
		}
		writeFile(t, dir, rel, text)
		run(t, dir, "add", rel)
	}
	commitAt(t, dir, "docs: checklist files", adoptedAt.Add(time.Minute))
}

// reviewedFiles are files the review.paths of processValues match, which
// adopt finish wants HEAD to hold.
var reviewedFiles = []string{"migrations/0001_init.sql", "src/auth/session.ts", "src/config/permissions.ts"}

// recordBase records branch.base main in the process standard of dir,
// unless it holds one, as a commit of its own.
func recordBase(t *testing.T, dir string) {
	t.Helper()
	values, err := CommittedProcess(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if values[baseBranchKey] != "" {
		return
	}
	values[baseBranchKey] = "main"
	data, err := RenderProcess(values)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ProcessPath, string(data))
	run(t, dir, "add", ProcessPath)
	commitAt(t, dir, "docs: base branch", adoptedAt)
}

// baselineDoc is an adoption baseline adopted at the merge base of HEAD
// of dir with origin/main, else at HEAD.
func baselineDoc(t *testing.T, dir string) string {
	t.Helper()
	at, err := exec.Command("git", "-C", dir, "merge-base", "HEAD", "refs/remotes/origin/main").Output()
	if err != nil {
		at = []byte(run(t, dir, "rev-parse", "HEAD"))
	}
	return "---\nadopted-at: " + strings.TrimSpace(string(at)) + "\n---\n# Adoption baseline\n"
}

// commitAt commits what is staged in dir with commit time when, such as
// after adoptedAt, when the tests decide gaps, whatever the clock says.
func commitAt(t *testing.T, dir, msg string, when time.Time) {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "commit", "-q", "-m", msg)
	cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+when.Format(time.RFC3339))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v %s", err, out)
	}
}

func adoptFinish(s *state.Store) (AdoptFinished, error) {
	return AdoptFinish(context.Background(), s, "demo-app", adoptedAt, AdoptFinishOptions{})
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
	// The project is not live yet, and the refusals say so.
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "demo-app is going live and its main checkout "+dir+" is on the base branch main") ||
		!strings.Contains(err.Error(), "git -C "+dir+" switch --no-track -c 'feat/ABC-<ticket number>-adopt-delivery-process' origin/main (as branch.pattern names branches, with the ticket of this work)") {
		t.Fatalf("finish on the base branch: %v", err)
	}
	run(t, dir, "switch", "-q", "--detach", "HEAD")
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "demo-app is going live and its main checkout "+dir+" is on a detached HEAD") ||
		!strings.Contains(err.Error(), "-c ") {
		t.Fatalf("finish on a detached HEAD: %v", err)
	}
	if recordJSON(t, s) != before {
		t.Fatal("a refused finish changed the record")
	}

	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	head := run(t, dir, "merge-base", "HEAD", "origin/main") // the commit of the base the adoption builds on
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
	if err != nil || !d.Retried || d.Updated || d.Snapshot == "" || d.Commit != run(t, dir, "merge-base", "HEAD", "origin/main") {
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

// The adoption's records commit takes the ticket key from the branch
// name, as commit.format places it.
func TestAdoptFinishCommitCarriesTheBranchTicket(t *testing.T) {
	s, dir := adoptRepo(t)
	commitChecklistFiles(t, dir, TeamSolo)
	values, err := CommittedProcess(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	values["commit.format"] = "ABC-<n>: <type>(<scope>): <subject>"
	data, err := RenderProcess(values)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ProcessPath, string(data))
	run(t, dir, "add", ProcessPath)
	commitAt(t, dir, "docs: commit format", adoptedAt)
	run(t, dir, "switch", "-q", "-c", "feat/ABC-7-adopt-delivery-process")
	if _, err := adoptFinish(s); err != nil {
		t.Fatal(err)
	}
	if msg := run(t, dir, "log", "-1", "--format=%s"); msg != "ABC-7: docs(project): adopt as a live project" {
		t.Errorf("commit message %q", msg)
	}
}

func TestAdoptFinishOnABranchCutBeforeTheAdoption(t *testing.T) {
	s, dir := adoptRepo(t)
	commitChecklistFiles(t, dir, TeamSolo)
	run(t, dir, "branch", "chore/old")
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	if _, err := adoptFinish(s); err != nil {
		t.Fatal(err)
	}
	// The adoption commit is on chore/adopt only: on a branch cut before
	// it, nothing is left to commit until a record change is made, and
	// that change is committed as a records update.
	run(t, dir, "switch", "-q", "chore/old")
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "already a live project") {
		t.Fatalf("finish with the adoption committed on another branch: %v", err)
	}
	addDecision(t, s, "use SQLite")
	d, err := adoptFinish(s)
	if err != nil || !d.Updated || d.Pending != 1 || d.Snapshot == "" {
		t.Fatalf("finish with a change pending: %+v %v", d, err)
	}
	if msg := run(t, dir, "log", "-1", "--format=%s"); msg != "docs(project): update records" {
		t.Errorf("records update message %q", msg)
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
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "-c ") {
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
	if base, err := committedBase(ctx, dir, "demo-app"); err != nil || base != "develop" {
		t.Fatalf("base = %q %v", base, err)
	}
	run(t, dir, "switch", "-q", "develop")
	run(t, dir, "merge", "-q", "--ff-only", "chore/process")
	_, err = SetProcess(ctx, s, "demo-app", map[string]string{"hooks": "none"})
	refused("process set on branch.base", "on the base branch develop", err)
	// Recording another base from the current one would commit onto the
	// branch the kit protects now: refused, whichever base is recorded.
	before = run(t, dir, "rev-parse", "HEAD")
	_, err = SetProcess(ctx, s, "demo-app", map[string]string{baseBranchKey: "main"})
	refused("process set branch.base=main from the base develop", "on the base branch develop", err)
	run(t, dir, "switch", "-q", "main")
	_, err = SetProcess(ctx, s, "demo-app", map[string]string{baseBranchKey: "develop"})
	refused("process set branch.base=develop from main", "on the base branch main", err)
	run(t, dir, "switch", "-q", "develop")
	if after := run(t, dir, "rev-parse", "HEAD"); after != before || run(t, dir, "rev-parse", "main") == after {
		t.Fatalf("a branch.base change landed on a base branch: %s", run(t, dir, "log", "--all", "-3", "--oneline"))
	}
}

func TestLiveProcessSetRefusesTheCurrentBase(t *testing.T) {
	s, dir := liveProject(t)
	ctx := context.Background()
	// No branch.base: origin's HEAD makes main the base. Recording another
	// existing branch from main must not commit onto main.
	run(t, dir, "branch", "feat/setup")
	before := run(t, dir, "rev-parse", "HEAD")
	_, err := SetProcess(ctx, s, "demo-app", map[string]string{baseBranchKey: "feat/setup"})
	if err == nil || !strings.Contains(err.Error(), "demo-app is a live project and its main checkout "+dir+" is on the base branch main") ||
		!strings.Contains(err.Error(), "-c ") {
		t.Fatalf("process set branch.base=feat/setup on main: %v", err)
	}
	if after := run(t, dir, "rev-parse", "HEAD"); after != before {
		t.Fatalf("a commit landed on the base branch: %s", run(t, dir, "log", "-3", "--oneline"))
	}
	// From a third branch it is recorded.
	run(t, dir, "switch", "-q", "-c", "chore/base")
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{baseBranchKey: "feat/setup"}); err != nil {
		t.Fatalf("process set branch.base from a third branch: %v", err)
	}
}

func TestLiveBaseRefusesABranchBaseItCannotUse(t *testing.T) {
	s, dir := liveProject(t)
	ctx := context.Background()
	run(t, dir, "switch", "-q", "-c", "work")
	long := "release/2026-q4-customer-facing-hotfix-branch"
	run(t, dir, "branch", long)
	run(t, dir, "update-ref", "refs/remotes/origin/develop", "HEAD")
	for _, c := range []struct{ value, want string }{
		{"refs/heads/main", "without a remote or refs/ prefix"},
		{"origin/main", "without a remote or refs/ prefix"},
		{"remotes/origin/main", "without a remote or refs/ prefix"},
		{"main develop", "want one branch name"},
		{"main..x", "want one branch name"},
		{"main.lock", "want one branch name"},
		{"`main`", "names `main`, which is not a local branch"},
		{"upstream/main", "names upstream/main, which is not a local branch"},
		{"nosuch", "names nosuch, which is not a local branch"},
		// A branch on origin alone gets the command that makes it local.
		{"develop", "on origin but not a local branch of " + dir + "; create it: git -C " + dir + " branch develop origin/develop, then retry"},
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
	// Any name git accepts for a branch that exists is the base, read in
	// full, by the same rule process set checks.
	run(t, dir, "branch", "hotfix+1")
	values := processValues(TeamSolo, nil)
	values[baseBranchKey] = "hotfix+1"
	if err := checkLiveBaseWith(ctx, dir, load(t, s), values); err != nil {
		t.Errorf("branch.base hotfix+1, off the base branch: %v", err)
	}
	values[baseBranchKey] = "  " + long + " "
	run(t, dir, "switch", "-q", long)
	if err := checkLiveBaseWith(ctx, dir, load(t, s), values); err == nil || !strings.Contains(err.Error(), "on the base branch "+long+",") {
		t.Errorf("on a long base branch: %v", err)
	}
}

func TestLiveProjectWithoutBaseFallsBackOrRefuses(t *testing.T) {
	s, dir := liveProject(t)
	ctx := context.Background()
	run(t, dir, "switch", "-q", "-c", "chore/no-base")
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{baseBranchKey: ""}); err != nil {
		t.Fatal(err)
	}
	// With no branch.base and no origin/HEAD, as after git init, remote
	// add and push, the base is the local main, as DefaultBranch finds it.
	run(t, dir, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
	if base, err := committedBase(ctx, dir, "demo-app"); err != nil || base != "main" {
		t.Fatalf("base = %q %v", base, err)
	}
	if w := BaseWarning(ctx, dir, load(t, s)); w != "" {
		t.Errorf("warning with a base found: %q", w)
	}
	run(t, dir, "switch", "-q", "main")
	run(t, dir, "merge", "-q", "--ff-only", "chore/no-base")
	_, err := SetProcess(ctx, s, "demo-app", map[string]string{"hooks": "none"})
	if err == nil || !strings.Contains(err.Error(), "on the base branch main") {
		t.Errorf("process set on main found by the fallback: %v", err)
	}

	// With neither main nor master the base is unknown: every commit point
	// refuses, status warns, and recording branch.base puts it right.
	run(t, dir, "branch", "-m", "main", "trunk")
	run(t, dir, "switch", "-q", "-c", "chore/base")
	want := "no branch.base is recorded, origin's HEAD names no branch and " + dir + " has no local main or master; record the right one on a branch other than the base: hrk project process set --project demo-app branch.base=<branch>"
	before := run(t, dir, "rev-parse", "HEAD")
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{"hooks": "none"}); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("process set with no known base: %v", err)
	}
	addDecision(t, s, "use SQLite")
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("records commit with no known base: %v", err)
	}
	if after := run(t, dir, "rev-parse", "HEAD"); after != before {
		t.Fatalf("a commit landed with no known base: %s", run(t, dir, "log", "-3", "--oneline"))
	}
	if w := BaseWarning(ctx, dir, load(t, s)); !strings.Contains(w, "every commit point refuses: "+want) {
		t.Errorf("warning: %q", w)
	}
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{baseBranchKey: "trunk"}); err != nil {
		t.Fatalf("record branch.base: %v", err)
	}
	if d, err := adoptFinish(s); err != nil || !d.Updated || d.Pending != 1 || d.Snapshot == "" {
		t.Fatalf("records commit once branch.base is recorded: %+v %v", d, err)
	}
	if msg := run(t, dir, "log", "-1", "--format=%s"); msg != "docs(project): update records" {
		t.Errorf("records update message %q", msg)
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
		if err == nil || !strings.Contains(err.Error(), "demo-app is a live project") ||
			!strings.Contains(err.Error(), "hrk project request <KEY> --project demo-app --stdin") {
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
			!strings.Contains(err.Error(), "hrk project request <KEY> --project demo-app --stdin") {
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

// Until the adoption's branch is merged into the base, status asks for
// the merge: every request is cut from the base.
func TestAdoptionUnmergedAsksForTheMerge(t *testing.T) {
	s, dir := adoptRepo(t)
	commitChecklistFiles(t, dir, TeamSolo)
	run(t, dir, "rm", "-q", AdoptionPath)
	run(t, dir, "commit", "-q", "-m", "no baseline on main")
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	run(t, dir, "revert", "--no-edit", "HEAD")
	if _, err := adoptFinish(s); err != nil {
		t.Fatal(err)
	}
	rec := load(t, s)
	ctx := context.Background()
	if got := AdoptionUnmerged(ctx, dir, rec); got != "merge chore/adopt into main through its pull request: main lacks "+AdoptionPath+", and every request's branch is cut from main" {
		t.Errorf("unmerged = %q", got)
	}
	r := Report{Name: "demo-app", Record: &rec, AdoptionUnmerged: AdoptionUnmerged(ctx, dir, rec)}
	if next := r.liveNext(); !strings.HasPrefix(next, "merge chore/adopt into main") {
		t.Errorf("next = %q", next)
	}
	run(t, dir, "switch", "-q", "main")
	if got := AdoptionUnmerged(ctx, dir, rec); !strings.HasPrefix(got, "merge chore/adopt into main") {
		t.Errorf("on main with chore/adopt unmerged = %q", got)
	}
	run(t, dir, "merge", "-q", "--ff-only", "chore/adopt")
	if got := AdoptionUnmerged(ctx, dir, rec); got != "" {
		t.Errorf("after the merge = %q", got)
	}
}

// A project live since before adopt finish wrote the baseline has no
// adoption.md on any ref: status gives its normal next steps, not a merge
// of a branch that does not exist.
func TestAdoptionUnmergedIgnoresAProjectLiveWithoutBaseline(t *testing.T) {
	s, dir := adoptRepo(t)
	commitChecklistFiles(t, dir, TeamSolo)
	run(t, dir, "rm", "-q", AdoptionPath)
	run(t, dir, "commit", "-q", "-m", "no baseline on main")
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	run(t, dir, "revert", "--no-edit", "HEAD")
	if _, err := adoptFinish(s); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "switch", "-q", "main")
	run(t, dir, "branch", "-q", "-D", "chore/adopt")
	rec := load(t, s)
	ctx := context.Background()
	if got := AdoptionUnmerged(ctx, dir, rec); got != "" {
		t.Errorf("on main = %q", got)
	}
	run(t, dir, "switch", "-q", "-c", "feature/x")
	if got := AdoptionUnmerged(ctx, dir, rec); got != "" {
		t.Errorf("on a side branch = %q", got)
	}
	r := Report{Name: "demo-app", Record: &rec}
	if next := r.liveNext(); strings.HasPrefix(next, "merge ") {
		t.Errorf("next = %q", next)
	}
}

// Every shared branch refuses a commit point, not the base alone:
// develop, release branches and the branches branch.protection names.
func TestSharedBranchesRefuseCommits(t *testing.T) {
	s, dir := liveProject(t)
	ctx := context.Background()
	run(t, dir, "switch", "-q", "-c", "chore/protection")
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{"branch.protection": "main and staging take no direct pushes; hotfix/* too"}); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "switch", "-q", "main")
	run(t, dir, "merge", "-q", "--ff-only", "chore/protection")
	for branch, why := range map[string]string{
		"develop":      "every team shares develop",
		"release/1.2":  "every team shares release/*",
		"staging":      "named by branch.protection",
		"hotfix/ABC-1": "named by branch.protection as hotfix/*",
	} {
		run(t, dir, "switch", "-q", "-c", branch, "main")
		_, err := SetProcess(ctx, s, "demo-app", map[string]string{"hooks": "none"})
		if err == nil || !strings.Contains(err.Error(), "is on "+branch+", a shared branch ("+why+")") ||
			!strings.Contains(err.Error(), "switch --no-track -c ") || !strings.Contains(err.Error(), " origin/main") {
			t.Errorf("process set on %s: %v", branch, err)
		}
		addDecision(t, s, "use SQLite on "+branch)
		if _, err := Commit(ctx, s, "demo-app", "docs(project): records"); err == nil || !strings.Contains(err.Error(), "a shared branch") {
			t.Errorf("records commit on %s: %v", branch, err)
		}
		run(t, dir, "switch", "-q", "main")
	}
	run(t, dir, "switch", "-q", "-c", "feat/ABC-2-hooks")
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{"hooks": "none"}); err != nil {
		t.Errorf("process set on a work branch: %v", err)
	}
}

func TestBranchWords(t *testing.T) {
	got := branchWords("master and develop take no direct pushes; release/<version>, (hotfix/*).", true)
	want := []string{"master", "and", "develop", "take", "no", "direct", "pushes", "release/*", "hotfix/*"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("branchWords = %q, want %q", got, want)
	}
	// Outside a pattern key a word with a placeholder is left out.
	if got := branchWords("work on GCD-<n>-<slug> branches cut from master", false); strings.Join(got, " ") != "work on branches cut from master" {
		t.Errorf("branchWords of branch.model = %q", got)
	}
}

// branch.model often names the work branches: its globs and patterns
// never make one shared, and neither does any value for a branch that
// branch.pattern names.
func TestSharedBranchSparesWorkBranches(t *testing.T) {
	for _, c := range []struct {
		values map[string]string
		branch string
		want   string
	}{
		{map[string]string{"branch.model": "work on GCD-<n>-<slug> branches cut from master, merged by pull request"}, "GCD-12-speed-link", ""},
		{map[string]string{"branch.model": "GitFlow: feature/* branches from develop, merge back into develop"}, "feature/login", ""},
		{map[string]string{"branch.model": "hotfix/* branches cut from master"}, "hotfix/1.2.1", ""},
		{map[string]string{"branch.model": "staging takes merged work only"}, "staging", "named by branch.model"},
		{map[string]string{"branch.protection": "hotfix/* takes no direct pushes", "branch.pattern": "hotfix/<slug>"}, "hotfix/x", ""},
		{map[string]string{"branch.protection": "hotfix/* takes no direct pushes"}, "hotfix/x", "named by branch.protection as hotfix/*"},
		{map[string]string{"branch.protection": "hotfix/<ticket> too"}, "hotfix/ABC-1", ""},
		{map[string]string{"release.branch-pattern": "rc/<version>"}, "rc/1.2", "named by release.branch-pattern as rc/*"},
		{map[string]string{"branch.pattern": "<type>/<slug>"}, "release/1.2", "every team shares release/*"},
	} {
		if got := sharedBranch(c.branch, c.values); got != c.want {
			t.Errorf("sharedBranch(%s, %v) = %q, want %q", c.branch, c.values, got, c.want)
		}
	}
}

// A live project whose adoption commit HEAD no longer holds, as after a
// squash merge of a branch an older kit recorded it on, is warned about,
// naming the baseline's adopted-at that stays.
func TestAdoptionOrphan(t *testing.T) {
	dir := newRepo(t)
	ctx := context.Background()
	base := run(t, dir, "rev-parse", "HEAD")
	run(t, dir, "switch", "-q", "-c", "adopt")
	run(t, dir, "commit", "-q", "--allow-empty", "-m", "adopt")
	tip := run(t, dir, "rev-parse", "HEAD")
	run(t, dir, "switch", "-q", "main")
	rec := Record{Mode: ModeLive, Adoption: &Adoption{Commit: base, At: adoptedAt}}
	if got := AdoptionOrphan(ctx, dir, rec); got != "" {
		t.Errorf("a commit of HEAD's history: %q", got)
	}
	if got := AdoptionOrphan(ctx, dir, Record{Adoption: &Adoption{Commit: tip}}); got != "" {
		t.Errorf("a project that is not live: %q", got)
	}
	rec.Adoption.Commit = tip
	writeFile(t, dir, AdoptionPath, "---\nadopted-at: "+base+"\n---\n# Adoption baseline\n")
	run(t, dir, "add", AdoptionPath)
	run(t, dir, "commit", "-q", "-m", "squashed adoption")
	got := AdoptionOrphan(ctx, dir, rec)
	if !strings.Contains(got, "the adoption commit "+shortSHA(tip)+" is not in the history of HEAD") ||
		!strings.Contains(got, AdoptionPath+" names adopted-at "+base+", a commit of the base, which stays") {
		t.Errorf("orphan: %q", got)
	}
}

// After a sync merge moved the merge base, finish --update-bases moves
// adopted-at and built-on to it when the files they cite did not change,
// and refuses naming the files that did.
func TestAdoptFinishUpdatesBasesAfterASyncMerge(t *testing.T) {
	s, dir := adoptRepo(t)
	commitChecklistFiles(t, dir, TeamSolo)
	run(t, dir, "update-ref", "refs/remotes/origin/main", "main")
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	old := run(t, dir, "merge-base", "HEAD", "origin/main")
	writeFile(t, dir, AdoptionPath, "---\nadopted-at: "+old+"\n---\n# Adoption baseline\n\nVersion from `package.json`.\n")
	writeFile(t, dir, AsBuiltPath, "---\nbuilt-on: "+old+"\n---\n# As built\n\n## Orders\n- Paid by card.\n  Evidence: `src/orders.ts`\n")
	run(t, dir, "add", AdoptionPath, AsBuiltPath)
	run(t, dir, "commit", "-q", "-m", "docs: baseline and as built")
	sync := func(file string) string {
		t.Helper()
		run(t, dir, "switch", "-q", "main")
		writeFile(t, dir, file, file+" changed\n")
		run(t, dir, "add", file)
		run(t, dir, "commit", "-q", "-m", "work on "+file)
		run(t, dir, "update-ref", "refs/remotes/origin/main", "main")
		run(t, dir, "switch", "-q", "chore/adopt")
		run(t, dir, "merge", "-q", "--no-ff", "-m", "sync", "origin/main")
		return run(t, dir, "merge-base", "HEAD", "origin/main")
	}
	update := AdoptFinishOptions{UpdateBases: true}

	mb := sync("src/orders.ts")
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "hrk project adopt finish demo-app --update-bases") {
		t.Fatalf("finish after a sync merge: %v", err)
	}
	if _, err := AdoptFinish(context.Background(), s, "demo-app", adoptedAt, update); err == nil ||
		!strings.Contains(err.Error(), "built-on of "+AsBuiltPath+" is "+shortSHA(old)+", and files it cites changed before "+shortSHA(mb)+": src/orders.ts") {
		t.Fatalf("finish with a cited file changed: %v", err)
	}
	if strings.Contains(run(t, dir, "status", "--porcelain"), AdoptionPath) {
		t.Fatal("a refused move left the baseline changed")
	}
	// The description is written again at the new merge base; another sync
	// moves only what the files it cites do not tell.
	writeFile(t, dir, AsBuiltPath, "---\nbuilt-on: "+mb+"\n---\n# As built\n\n## Orders\n- Paid by card.\n  Evidence: `src/orders.ts`\n")
	run(t, dir, "commit", "-q", "-am", "docs: as built again")
	mb = sync("other.txt")
	d, err := AdoptFinish(context.Background(), s, "demo-app", adoptedAt, update)
	if err != nil || d.Commit != mb || len(d.Bases) != 2 || d.BasesCommit == "" ||
		d.Bases[0] != "adopted-at of "+AdoptionPath+": "+shortSHA(old)+" -> "+shortSHA(mb) {
		t.Fatalf("finish with the bases moved: %+v %v", d, err)
	}
	if body := run(t, dir, "show", d.BasesCommit+":"+AdoptionPath); !strings.Contains(body, "adopted-at: "+mb+"\n") || !strings.Contains(body, "Version from `package.json`.") {
		t.Errorf("moved baseline:\n%s", body)
	}
	if msg := run(t, dir, "log", "-1", "--format=%s", d.BasesCommit); msg != "docs(handbook): describe the merge base "+shortSHA(mb) {
		t.Errorf("move commit: %q", msg)
	}
}
