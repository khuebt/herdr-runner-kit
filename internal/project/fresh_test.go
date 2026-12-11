package project

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// remoteRepo is a bare repository seeded from a new repository, which
// stays as the place commits are made and pushed from, and a clone of it,
// the checkout the kit reads.
func remoteRepo(t *testing.T) (seed, bare, work string) {
	t.Helper()
	seed = newRepo(t)
	bare = filepath.Join(t.TempDir(), "origin.git")
	run(t, seed, "clone", "-q", "--bare", seed, bare)
	work = filepath.Join(t.TempDir(), "demo-app")
	run(t, seed, "clone", "-q", bare, work)
	return seed, bare, work
}

// advance commits n empty commits in seed and pushes them, with tag when
// given, to bare.
func advance(t *testing.T, seed, bare string, n int, tag string) string {
	t.Helper()
	for range n {
		run(t, seed, "commit", "-q", "--allow-empty", "-m", "upstream work")
	}
	if tag != "" {
		run(t, seed, "tag", tag)
	}
	run(t, seed, "push", "-q", "--tags", bare, "main")
	return run(t, seed, "rev-parse", "HEAD")
}

func TestRefreshFetchesTheRemoteAndLeavesTheCheckout(t *testing.T) {
	seed, bare, work := remoteRepo(t)
	ctx := context.Background()
	localMain := run(t, work, "rev-parse", "main")
	upstream := advance(t, seed, bare, 2, "v1.10.0")
	values := map[string]string{baseBranchKey: "main"}

	f := Refresh(ctx, work, values)
	if !f.Fetched || f.Stale() || f.Remote != "origin" || f.Ref != "origin/main" || f.Commit != upstream || f.Behind != 2 {
		t.Fatalf("refresh: %+v", f)
	}
	if got := run(t, work, "rev-parse", "main"); got != localMain {
		t.Errorf("the local base moved: %s, want %s", got, localMain)
	}
	if !strings.Contains(run(t, work, "tag", "--list"), "v1.10.0") {
		t.Error("the tags were not fetched")
	}
	warn := strings.Join(f.Warnings(work, time.Now()), "\n")
	if !strings.Contains(warn, "the local branch main is 2 commit(s) behind origin/main") ||
		!strings.Contains(warn, "git -C "+shellCommand([]string{work})+" fetch origin main:main") {
		t.Errorf("warnings: %s", warn)
	}
	if f.Line() != "origin/main at "+shortSHA(upstream)+" (fetched now)" {
		t.Errorf("line: %s", f.Line())
	}

	// A detached HEAD fetches and reads the same.
	run(t, work, "switch", "-q", "--detach", "HEAD")
	upstream = advance(t, seed, bare, 1, "")
	if f := Refresh(ctx, work, values); !f.Fetched || f.Commit != upstream || f.Head != localMain || f.Behind != 3 {
		t.Errorf("refresh on a detached HEAD: %+v", f)
	}

	// The facts name the commit they describe and read history there.
	facts, err := ReadFacts(ctx, work, DefaultFactsCommits)
	if err != nil || facts.History != "origin/main" || !strings.Contains(facts.Text(), "base: origin/main at "+shortSHA(upstream)+" (fetched now)\n") ||
		!strings.Contains(facts.Text(), "checkout: HEAD "+shortSHA(localMain)+", a different commit: read the base at "+shortSHA(upstream)) {
		t.Errorf("facts: %v\n%s", err, facts.Text())
	}
}

func TestRefreshWarnsAndRefusesWhenTheFetchFails(t *testing.T) {
	_, _, work := remoteRepo(t)
	ctx := context.Background()
	run(t, work, "fetch", "-q", "origin") // FETCH_HEAD, the last good fetch
	run(t, work, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	f := Refresh(ctx, work, map[string]string{baseBranchKey: "main"})
	if !f.Stale() || f.Fetched || f.Ref != "origin/main" || f.LastFetch.IsZero() {
		t.Fatalf("refresh: %+v", f)
	}
	now := time.Now()
	warn := strings.Join(f.Warnings(work, now), "\n")
	if !strings.Contains(warn, "warning: could not fetch origin: fatal: ") || !strings.Contains(warn, "possibly stale (last successful fetch: under a minute ago)") {
		t.Errorf("warnings: %s", warn)
	}
	err := f.Refusal(work, false, now)
	if err == nil || !strings.Contains(err.Error(), "could not fetch origin in "+work) || !strings.Contains(err.Error(), "or pass --allow-stale-refs to continue on the refs as they are") {
		t.Errorf("refusal: %v", err)
	}
	if err := f.Refusal(work, true, now); err != nil {
		t.Errorf("refusal with the flag: %v", err)
	}
	if !strings.Contains(f.Line(), "(possibly stale: the fetch failed)") {
		t.Errorf("line: %s", f.Line())
	}
}

// A tag the remote moved is not taken, and leaves the branches fresh: the
// refs are not stale, the note says why, and fetch.prune prunes nothing.
func TestRefreshWithAMovedTag(t *testing.T) {
	seed, bare, work := remoteRepo(t)
	ctx := context.Background()
	run(t, seed, "push", "-q", bare, "main:gone")
	advance(t, seed, bare, 1, "prod")
	run(t, work, "fetch", "-q", "--tags", "origin")
	run(t, work, "config", "fetch.prune", "true")
	run(t, seed, "tag", "-f", "prod", "HEAD~1")
	run(t, seed, "push", "-q", "-f", bare, "refs/tags/prod", ":gone")
	upstream := advance(t, seed, bare, 1, "v2")
	f := Refresh(ctx, work, map[string]string{baseBranchKey: "main"})
	if !f.Fetched || f.Stale() || f.Commit != upstream || !strings.Contains(f.TagError, "prod") {
		t.Fatalf("refresh: %+v", f)
	}
	if f.Refusal(work, false, time.Now()) != nil {
		t.Error("a moved tag refuses")
	}
	if warn := strings.Join(f.Warnings(work, time.Now()), "\n"); !strings.Contains(warn, "note: some tags of origin were not updated (") {
		t.Errorf("warnings: %s", warn)
	}
	if !strings.Contains(run(t, work, "tag", "--list"), "v2") {
		t.Error("the new tag was not fetched")
	}
	if !strings.Contains(run(t, work, "branch", "-r"), "origin/gone") {
		t.Error("the fetch pruned a remote-tracking branch")
	}
}

// Several remotes, none origin and none the base's: the kit cannot tell
// which to fetch, so it warns, names them and refuses the steps that write.
func TestRefreshWithAnAmbiguousRemote(t *testing.T) {
	_, bare, work := remoteRepo(t)
	run(t, work, "remote", "rename", "origin", "upstream")
	run(t, work, "remote", "add", "fork", bare)
	run(t, work, "config", "--unset", "branch.main.remote")
	f := Refresh(context.Background(), work, map[string]string{baseBranchKey: "main"})
	if !f.Stale() || f.Fetched || strings.Join(f.Remotes, ",") != "fork,upstream" {
		t.Fatalf("refresh: %+v", f)
	}
	if warn := strings.Join(f.Warnings(work, time.Now()), "\n"); !strings.Contains(warn, "warning: the remote of the base branch main is ambiguous: the repository has the remotes fork, upstream") {
		t.Errorf("warnings: %s", warn)
	}
	err := f.Refusal(work, false, time.Now())
	if err == nil || !strings.Contains(err.Error(), "config branch.main.remote <remote>, or pass --allow-stale-refs") {
		t.Errorf("refusal: %v", err)
	}
	run(t, work, "config", "branch.main.remote", "upstream")
	if f := Refresh(context.Background(), work, map[string]string{baseBranchKey: "main"}); !f.Fetched || f.Ref != "upstream/main" {
		t.Errorf("with the branch remote set: %+v", f)
	}
}

func TestRefreshWithoutARemoteReadsTheLocalBranch(t *testing.T) {
	dir := newRepo(t)
	f := Refresh(context.Background(), dir, map[string]string{baseBranchKey: "main"})
	if f.Remote != "" || f.Stale() || f.Ref != "main" || f.Commit != run(t, dir, "rev-parse", "main") {
		t.Fatalf("refresh: %+v", f)
	}
	if warn := strings.Join(f.Warnings(dir, time.Now()), "\n"); !strings.Contains(warn, "note: "+dir+" has no remote to fetch, so the kit reads the local branch main as it is") {
		t.Errorf("warnings: %s", warn)
	}
	if f.Refusal(dir, false, time.Now()) != nil {
		t.Error("a repository without a remote is refused")
	}
}

func TestRefreshInAShallowClone(t *testing.T) {
	seed, bare, _ := remoteRepo(t)
	advance(t, seed, bare, 3, "")
	shallow := filepath.Join(t.TempDir(), "shallow")
	run(t, seed, "clone", "-q", "--depth", "1", "file://"+bare, shallow)
	f := Refresh(context.Background(), shallow, map[string]string{baseBranchKey: "main"})
	if !f.Fetched || !f.Shallow || f.Ref != "origin/main" || f.MergeBase(context.Background(), shallow) != f.Commit {
		t.Fatalf("refresh: %+v", f)
	}
	if warn := strings.Join(f.Warnings(shallow, time.Now()), "\n"); !strings.Contains(warn, "note: shallow clone") {
		t.Errorf("warnings: %s", warn)
	}
}

// The base each adoption step reads is kept in the decision log, so a
// later step says how far the repository moved since.
func TestMovedSinceTheAudit(t *testing.T) {
	seed, bare, work := remoteRepo(t)
	ctx := context.Background()
	s := registered(t, work)
	values := map[string]string{baseBranchKey: "main"}
	f := Refresh(ctx, work, values)
	if err := NoteAdoptionStage(s, "demo-app", AdoptAuditStage, f, time.Now()); err != nil {
		t.Fatal(err)
	}
	// A step on possibly stale refs is recorded so, and not counted from.
	stale := f
	stale.FetchError, stale.Commit = "offline", "abcdef0123456789abcdef0123456789abcdef01"
	if err := NoteAdoptionStage(s, "demo-app", AdoptDocsStage, stale, time.Now()); err != nil {
		t.Fatal(err)
	}
	rec := load(t, s)
	if got := lastBaseSeen(rec); got.Commit != shortSHA(f.Commit) || got.Ref != "origin/main" || got.Step != stepAudit {
		t.Fatalf("base seen: %+v in %s", got, decisionTexts(rec))
	}
	if text := decisionTexts(rec); !strings.Contains(text, "adoption docs started (base origin/main at "+shortSHA(stale.Commit)+", possibly stale)") {
		t.Errorf("decisions: %s", text)
	}
	if moved := MovedSince(ctx, work, rec, f); moved != "" {
		t.Errorf("moved without a commit: %s", moved)
	}
	advance(t, seed, bare, 2, "")
	f = Refresh(ctx, work, values)
	if moved := MovedSince(ctx, work, rec, f); !strings.Contains(moved, "the repository moved 2 commit(s) on origin/main since the adoption audit at") || strings.Contains(moved, "a lot") {
		t.Errorf("moved: %s", moved)
	}
	advance(t, seed, bare, MovedALot, "")
	f = Refresh(ctx, work, values)
	if moved := MovedSince(ctx, work, rec, f); !strings.Contains(moved, "that is a lot: consider running the audit again (hrk project run adopt-audit --project demo-app)") {
		t.Errorf("moved a lot: %s", moved)
	}
}

// The steps that commit refuse while the fetch fails, unless told to go
// on with the refs as they are; the dry run says so.
func TestAdoptionStepsRefuseStaleRefs(t *testing.T) {
	s, dir := decidedAdoption(t)
	ctx := context.Background()
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	run(t, dir, "remote", "add", "origin", filepath.Join(t.TempDir(), "gone.git"))
	stale := "or pass --allow-stale-refs to continue on the refs as they are"
	if _, err := ApplyAdoption(ctx, s, "demo-app", false, false); err == nil || !strings.Contains(err.Error(), "could not fetch origin") || !strings.Contains(err.Error(), stale) {
		t.Fatalf("apply on stale refs: %v", err)
	}
	if a, err := ApplyAdoption(ctx, s, "demo-app", true, false); err != nil || !strings.Contains(a.Refusal, stale) {
		t.Fatalf("dry run on stale refs: %q %v", a.Refusal, err)
	}
	if _, err := AdoptFinish(ctx, s, "demo-app", adoptedAt, AdoptFinishOptions{}); err == nil || !strings.Contains(err.Error(), stale) {
		t.Fatalf("finish on stale refs: %v", err)
	}
	if _, err := ApplyAdoption(ctx, s, "demo-app", false, true); err != nil {
		t.Fatalf("apply with the flag: %v", err)
	}
	for _, stage := range []string{AdoptDocsStage, AdoptBaselineStage} {
		d := NewStageData(load(t, s), dir, Tools{}, "", time.Now())
		if err := AdoptStageData(ctx, s, &d, stage, false); err == nil || !strings.Contains(err.Error(), stale) {
			t.Errorf("%s on stale refs: %v", stage, err)
		}
		if err := AdoptStageData(ctx, s, &d, stage, true); err != nil || d.BaseRef != "origin/main" || d.BaseCommit == "" {
			t.Errorf("%s with the flag: %v %+v", stage, err, d.Fresh)
		}
	}
}

// adoptionChecksYAML is applyGapsYAML with the checks the audit found
// safe: one the adoption breaks, one that fails at the base already, and
// one the audit could not run, which finish never runs.
const adoptionChecksYAML = applyGapsYAML + `checks:
  - {command: "test ! -e broken.txt", result: pass}
  - {command: "false", result: fail}
  - {command: "touch ran.txt", result: could-not-run}
`

// Finish runs the checks kept at import, only once the user lets it: at
// HEAD, and those that fail there at the base too. It refuses a check the
// adoption broke, one it could not compare, and an as-built description
// built on another commit.
func TestAdoptFinishComparesTheRepositoryChecks(t *testing.T) {
	s, dir := adoptRepo(t)
	audit := auditTask(t, s, task.Done)
	imported, err := ImportGaps(s, "demo-app", []byte(adoptionChecksYAML), AuditSource{Task: audit.ID, Report: audit.FinishedAt}, adoptedAt)
	if err != nil || len(imported.Checks) != 3 || imported.CheckError != nil {
		t.Fatalf("import: %+v %v", imported, err)
	}
	// What the out folder holds later is never run.
	writeFile(t, filepath.Join(s.TaskDir(audit.ID), "out"), GapsFile, applyGapsYAML+"checks:\n  - {command: \"touch pwned.txt\", result: pass}\n")
	if _, err := decideGaps(s, "A1 keep", true); err != nil {
		t.Fatal(err)
	}
	commitChecklistFiles(t, dir, TeamSolo)
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	finish := func(o AdoptFinishOptions) (AdoptFinished, error) {
		return AdoptFinish(context.Background(), s, "demo-app", adoptedAt, o)
	}
	runChecks := AdoptFinishOptions{RunChecks: true}

	writeFile(t, dir, AsBuiltPath, "---\nbuilt-on: "+run(t, dir, "rev-parse", "HEAD")+"\n---\n# As built\n")
	writeFile(t, dir, "broken.txt", "the adoption broke a check\n")
	run(t, dir, "add", AsBuiltPath, "broken.txt")
	commitAt(t, dir, "docs: as built", adoptedAt.Add(time.Minute))
	mergeBase := run(t, dir, "merge-base", "HEAD", "origin/main")
	if _, err := finish(runChecks); err == nil || !strings.Contains(err.Error(), "is not "+shortSHA(mergeBase)+", the merge base of HEAD and origin/main, so the description may describe another commit") {
		t.Fatalf("finish with built-on past the merge base: %v", err)
	}
	writeFile(t, dir, AsBuiltPath, "---\nbuilt-on: "+mergeBase+"\n---\n# As built\n")
	run(t, dir, "add", AsBuiltPath)
	commitAt(t, dir, "docs: as built at the merge base", adoptedAt.Add(time.Minute))
	before := recordJSON(t, s)
	if _, err := finish(AdoptFinishOptions{}); err == nil || !strings.Contains(err.Error(), "running each in "+dir+" with your environment: `test ! -e broken.txt`, `false`; read them") ||
		strings.Contains(err.Error(), "touch") {
		t.Fatalf("finish without the user's leave to run the checks: %v", err)
	}
	if _, err := finish(AdoptFinishOptions{RunChecks: true, SkipChecks: true}); err == nil {
		t.Fatal("finish with both check flags")
	}
	if _, err := finish(runChecks); err == nil || !strings.Contains(err.Error(), "the adoption broke the repository's own check(s), which pass at "+shortSHA(mergeBase)) ||
		!strings.Contains(err.Error(), "`test ! -e broken.txt`") || strings.Contains(err.Error(), "`false`") {
		t.Fatalf("finish with a broken check: %v", err)
	}
	if recordJSON(t, s) != before || strings.Contains(run(t, dir, "worktree", "list"), "adopt-base-") {
		t.Fatal("a refused finish changed the record or left the base's worktree")
	}
	run(t, dir, "rm", "-q", "broken.txt")
	commitAt(t, dir, "fix: the check", adoptedAt.Add(time.Minute))

	// A check whose command the base lacks proves nothing there.
	setChecks := func(cs ...AuditCheck) {
		t.Helper()
		if _, err := Update(s, "demo-app", func(r *Record) error { r.Adoption.Checks = cs; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	setChecks(append(imported.Checks, AuditCheck{Command: "no-such-tool-xyz --lint", Result: "pass"})...)
	if _, err := finish(runChecks); err == nil || !strings.Contains(err.Error(), "could not compare them with "+shortSHA(mergeBase)) ||
		!strings.Contains(err.Error(), "`no-such-tool-xyz --lint` (at the base it failed for its environment") || !strings.Contains(err.Error(), "pass --skip-checks") {
		t.Fatalf("finish with a check it cannot compare: %v", err)
	}
	setChecks(imported.Checks...)
	d, err := finish(runChecks)
	if err != nil || len(d.Checks) != 2 || !d.Checks[0].Head || d.Checks[1].Head || !d.Checks[1].BaseRan || d.Checks[1].Base || d.Checks[1].Uncompared != "" || d.Commit != mergeBase {
		t.Fatalf("finish: %+v %v", d, err)
	}
	for _, f := range []string{"ran.txt", "pwned.txt"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Errorf("finish ran the check that writes %s", f)
		}
	}
	if text := decisionTexts(load(t, s)); !strings.Contains(text, "adopted as a live project at "+shortSHA(mergeBase)+" (base origin/main at "+shortSHA(mergeBase)+"); compared 2 of the repository's own check(s)") {
		t.Errorf("decisions: %s", text)
	}
}

// A check that fails at the base while the checkout holds dependencies the
// base's worktree lacks is not compared; a check that outlives its timeout
// is stopped with everything it started.
func TestRepositoryChecksAtTheirLimits(t *testing.T) {
	dir := newRepo(t)
	ctx := context.Background()
	if err := os.Mkdir(filepath.Join(dir, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	head := run(t, dir, "rev-parse", "HEAD")
	var progress strings.Builder
	runs, err := compareChecks(ctx, &progress, dir, head, []AuditCheck{{Command: "false", Result: "pass"}})
	if err != nil || len(runs) != 1 || !strings.Contains(runs[0].Uncompared, "lacks the checkout's node_modules") {
		t.Fatalf("runs: %+v %v", runs, err)
	}
	if p := progress.String(); !strings.Contains(p, "check 1/1 at HEAD: false\n") || !strings.Contains(p, "check 1/1 at the base "+shortSHA(head)+": false\n") {
		t.Errorf("progress: %q", p)
	}

	old := CheckTimeout
	CheckTimeout = time.Second
	t.Cleanup(func() { CheckTimeout = old })
	start := time.Now()
	ok, code, out := runCheck(ctx, dir, "sleep 30 & echo $! > child.pid; wait")
	if ok || code != -1 || !strings.Contains(out, "was stopped after 1s") || time.Since(start) > 10*time.Second {
		t.Fatalf("timed out check: %v %d %q after %s", ok, code, out, time.Since(start))
	}
	pid := strings.TrimSpace(readFile(t, dir, "child.pid"))
	if err := exec.Command("kill", "-0", pid).Run(); err == nil {
		t.Errorf("the check's child %s outlived it", pid)
	}
	if ok, _, out := runCheck(ctx, dir, "echo token=ghp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa; false"); ok || strings.Contains(out, "ghp_") {
		t.Errorf("failing output: %q", out)
	}
}

func TestParseAuditChecks(t *testing.T) {
	if got, err := ParseAuditChecks([]byte(adoptionChecksYAML)); err != nil || len(got) != 3 || got[0].Command != "test ! -e broken.txt" {
		t.Fatalf("checks: %+v %v", got, err)
	}
	if _, err := ParseGaps([]byte(adoptionChecksYAML)); err != nil {
		t.Fatalf("gaps beside the checks: %v", err)
	}
	for _, bad := range []string{
		"checks:\n  - {command: \"\", result: pass}\n",
		"checks:\n  - {command: lint, result: maybe}\n",
		"checks:\n  - {command: \"curl -H 'Authorization: Bearer ghp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'\", result: pass}\n",
	} {
		if _, err := ParseAuditChecks([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
