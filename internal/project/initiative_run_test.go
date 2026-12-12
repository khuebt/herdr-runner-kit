package project

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// threePhases has P3 after both P1 and P2, which a milestone's feature
// could not be.
const threePhases = twoPhases + `  - id: P3
    ticket: GCD-43
    title: Agent dashboard
    dependsOn: [P1, P2]
    branch: GCD-43-ai-dashboard
    paths: [apps/web/src/dashboard/**]
`

var phaseList = []Phase{
	{ID: "P1", Ticket: "GCD-41", Title: "Shadow pipeline", Branch: "GCD-41-shadow", Migration: true},
	{ID: "P2", Ticket: "GCD-42", Title: "Replies", Branch: "GCD-42-replies", DependsOn: []string{"P1"}},
	{ID: "P3", Ticket: "GCD-43", Title: "Dashboard", Branch: "GCD-43-dashboard", DependsOn: []string{"P1", "P2"}},
}

// phaseRunner is a runner run spawned for phase ph, with status, after
// the given tasks, on branch; created says whether it created the branch.
func phaseRunner(ph Phase, status task.Status, branch string, created bool, after ...string) *task.Task {
	return &task.Task{
		ID: "t-" + ph.ID + "-" + string(status), Project: "demo-app", Ticket: ph.Ticket, Status: status, After: after,
		Node:     &task.Node{ID: ph.ID, Type: NodePhase, Title: ph.Title, DependsOn: ph.DependsOn, Paths: ph.Paths, Migration: ph.Migration},
		Worktree: &task.Worktree{Branch: branch, Base: "main", BranchCreated: &created},
	}
}

func planPhases(tasks []*task.Task, branches ...string) ([]PhaseStep, error) {
	return PlanPhases(PhaseInput{
		Project: "demo-app", Slug: "ai-agent", Phases: phaseList, Tasks: tasks, Base: "main",
		BranchTaken: func(b string) string {
			if slices.Contains(branches, b) {
				return b
			}
			return ""
		},
	})
}

func TestPlanPhasesMapsTheChain(t *testing.T) {
	steps, err := planPhases(nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, st := range steps {
		got = append(got, st.Phase.ID+" "+st.Stage+" "+st.Branch+" from "+st.Base+" wave "+string(rune('0'+st.Wave))+" after "+strings.Join(st.Node.DependsOn, ","))
		if st.Node.Type != NodePhase || st.Added || st.Done != nil || st.Live != nil || st.Replace != nil {
			t.Errorf("step %+v", st)
		}
	}
	want := []string{
		"P1 ai-agent/P1 GCD-41-shadow from main wave 1 after ",
		"P2 ai-agent/P2 GCD-42-replies from main wave 2 after P1",
		"P3 ai-agent/P3 GCD-43-dashboard from main wave 3 after P1,P2",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("steps:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// A branch that exists and no runner of the phase created is refused.
	if _, err := planPhases(nil, "GCD-42-replies"); err == nil || !strings.Contains(err.Error(), "branch GCD-42-replies already exists") {
		t.Errorf("taken branch: %v", err)
	}
}

func TestPlanPhasesRunsAFailedPhaseAgainWithItsDependents(t *testing.T) {
	p1 := phaseRunner(phaseList[0], task.Done, "GCD-41-shadow", true)
	p2 := phaseRunner(phaseList[1], task.Failed, "GCD-42-replies", true, p1.ID)
	p2.Error = "the agent stopped"
	p3 := phaseRunner(phaseList[2], task.Failed, "GCD-43-dashboard", false, p1.ID, p2.ID)
	p3.Error = "parent " + p2.ID + " failed"
	steps, err := planPhases([]*task.Task{p1, p2, p3}, "GCD-41-shadow", "GCD-42-replies")
	if err != nil {
		t.Fatal(err)
	}
	if steps[0].Done != p1 || steps[0].Ended != nil {
		t.Errorf("P1 = %+v", steps[0])
	}
	// The failed phase runs again on a new branch, since its runner created
	// its own, cut from the base again so cleanup checks it against the
	// base.
	if st := steps[1]; st.Done != nil || st.Ended != p2 || st.Branch != "GCD-42-replies-r1" || st.Base != "main" {
		t.Errorf("P2 = %+v", st)
	}
	// Its dependent, blocked by it, runs again after it, from the base.
	if st := steps[2]; st.Ended != p3 || st.Branch != "GCD-43-dashboard" || st.Base != "main" {
		t.Errorf("P3 = %+v", st)
	}
	runners := PhaseRunners("demo-app", phaseList, []*task.Task{p1, p2, p3})
	if id, bt := blockedBy(phaseList[2], phaseList, runners); id != "P2" || bt != p2 {
		t.Errorf("P3 blocked by %q %v", id, bt)
	}
	if id, _ := blockedBy(phaseList[1], phaseList, runners); id != "" {
		t.Errorf("P2 blocked by %q", id)
	}
}

func TestPlanPhasesIsIdempotent(t *testing.T) {
	p1 := phaseRunner(phaseList[0], task.Running, "GCD-41-shadow", true)
	p2 := phaseRunner(phaseList[1], task.Queued, "GCD-42-replies", false, p1.ID)
	p3 := phaseRunner(phaseList[2], task.Queued, "GCD-43-dashboard", false, p1.ID, p2.ID)
	steps, err := planPhases([]*task.Task{p1, p2, p3}, "GCD-41-shadow")
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []*task.Task{p1, p2, p3} {
		if steps[i].Live != want || steps[i].Branch != "" {
			t.Errorf("%s = %+v, want %s kept", steps[i].Phase.ID, steps[i].ChainStep, want.ID)
		}
	}
	// A waiting runner that no longer waits for its dependency's newest
	// runner is replaced.
	p3.After = []string{p1.ID}
	steps, err = planPhases([]*task.Task{p1, p2, p3}, "GCD-41-shadow")
	if err != nil {
		t.Fatal(err)
	}
	if st := steps[2]; st.Replace != p3 || st.Live != nil {
		t.Errorf("P3 = %+v", st)
	}
}

func TestPlanPhasesRefusesARunnerItDidNotStart(t *testing.T) {
	hand := &task.Task{ID: "t9", Project: "demo-app", Ticket: "GCD-42", Status: task.Running}
	if _, err := planPhases([]*task.Task{hand}); err == nil || !strings.Contains(err.Error(), "t9 carries ticket GCD-42 of phase P2 and is running") {
		t.Errorf("hand runner: %v", err)
	}
	// A request runner of the ticket and a review are not the phase's
	// work.
	draft := &task.Task{ID: "t10", Project: "demo-app", Ticket: "GCD-42", Stage: RequestStage, Status: task.Running}
	review := &task.Task{ID: "t11", Project: "demo-app", Ticket: "GCD-42", Status: task.Queued, Review: &task.Review{Of: "t1"}}
	if _, err := planPhases([]*task.Task{draft, review}); err != nil {
		t.Errorf("request runner and review: %v", err)
	}
}

func TestPhaseReview(t *testing.T) {
	values := map[string]string{"review.paths": "migrations/**, src/auth/**"}
	for _, c := range []struct {
		ph   Phase
		want string
	}{
		{Phase{Migration: true, Paths: []string{"src/chat/**"}}, "it has a migration"},
		{Phase{Paths: []string{"src/chat/**", "src/auth/session.ts"}}, "its paths src/auth/session.ts meet review.paths src/auth/**"},
		{Phase{Paths: []string{"src/**"}}, "its paths src/** meet review.paths src/auth/**"},
		{Phase{Paths: []string{"**/*.sql"}}, "its paths **/*.sql meet review.paths migrations/**"},
		{Phase{Paths: []string{"src/chat/*.ts", "apps/web/**"}}, ""},
		{Phase{}, ""},
	} {
		got, why := phaseReview(c.ph, values)
		if got != (c.want != "") || why != c.want {
			t.Errorf("%+v: %v %q, want %q", c.ph, got, why, c.want)
		}
	}
	if got, _ := phaseReview(Phase{Paths: []string{"src/auth/**"}}, nil); got {
		t.Error("a review without review.paths")
	}
}

// runPhases prepares the run of initiative ai-agent of p with the tasks
// of s.
func runPhases(s *state.Store, p state.Project) (InitiativeRun, error) {
	tasks, err := s.List()
	if err != nil {
		return InitiativeRun{}, err
	}
	return PrepareInitiativeRun(context.Background(), s, p, "ai-agent", tasks, func(string) string { return "" })
}

// startPhase prepares step i of run and records runner status for it.
func startPhase(t *testing.T, s *state.Store, run InitiativeRun, i int, status task.Status, after ...string) (PhaseStart, *task.Task) {
	t.Helper()
	ps, err := StartPhase(s, "demo-app", run, run.Steps[i], "Lan Pham", initiativeAt)
	if err != nil {
		t.Fatal(err)
	}
	created := false
	tk := &task.Task{
		Kind: ps.Kind, Agent: "claude", Title: ps.Phase.Ticket, Owner: task.ProjectOwner("demo-app"), Project: "demo-app",
		Ticket: ps.Phase.Ticket, Gate: task.GateAuto, Status: status, UseWorktree: true, After: after,
		Worktree: &task.Worktree{Branch: ps.Branch, Base: ps.Base, BranchCreated: &created},
		Node:     run.Steps[i].TaskNode(),
	}
	if err := s.Create(tk); err != nil {
		t.Fatal(err)
	}
	if err := RecordPhaseWork(s, "demo-app", ps, tk, ""); err != nil {
		t.Fatal(err)
	}
	return ps, tk
}

func TestInitiativeRunRecordsEachPhaseAsARequest(t *testing.T) {
	s, p, _ := approvedInitiative(t)
	// GCD-42 was taken in before the pack; its request runner's card is
	// linked rather than replaced.
	drafter := draftRequest(t, s, p, "GCD-42", draftedCard("GCD-42", "src/chat/replies.ts"), "class -> medium", "route -> code+review")
	run, err := runPhases(s, p)
	if err != nil {
		t.Fatal(err)
	}
	if run.PackPath != InitiativePackDir("ai-agent", 1)+"/pack.md" || run.Base != "main" || len(run.Steps) != 2 {
		t.Fatalf("run = %+v", run)
	}
	if st := run.Steps[0]; !st.Review || st.ReviewWhy != "it has a migration" || st.Branch != "GCD-41-ai-shadow-pipeline" {
		t.Errorf("P1 = %+v", st)
	}
	if st := run.Steps[1]; st.Review || st.Wave != 2 {
		t.Errorf("P2 = %+v", st)
	}

	ps1, t1 := startPhase(t, s, run, 0, task.Starting)
	if ps1.Kind != RequestKindCode || !ps1.Created || ps1.Request.Class != "large" || ps1.Request.Route != "initiative:ai-agent" {
		t.Errorf("P1 start = %+v", ps1.RequestStart)
	}
	card, err := os.ReadFile(ps1.Draft)
	if err != nil || filepath.Dir(ps1.Draft) != filepath.Join(s.ProjectDir("demo-app"), "phase-cards") {
		t.Fatalf("card %s: %v", ps1.Draft, err)
	}
	for _, want := range []string{
		"key: GCD-41\n", "route: initiative:ai-agent\n", "initiative: ai-agent\n", "source: initiative ai-agent, phase P1 of GCD-19\n",
		"Phase P1 of initiative ai-agent: Shadow pipeline, no replies to customers. The approved delta pack " + run.PackPath,
		"Out of scope: the other phases of the pack, P2 (GCD-42).", "- `apps/server/src/modules/ai-agent/**`",
		"feature flag `ai_agent_shadow`", "follow the pack's sections \"Migration order\" and \"Rollback\" for P1",
	} {
		if !strings.Contains(string(card), want) {
			t.Errorf("card lacks %q:\n%s", want, card)
		}
	}
	prompt, err := RequestWorkPrompt(task.Claude, "demo-app", ps1.RequestStart, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"This request is phase P1 of initiative ai-agent, from request GCD-19, whose delta pack " + run.PackPath + " the user approved",
		"cp -- " + ps1.Draft + " handbook/product/requests/GCD-41.md", "An independent review runner reads your branch",
		"- migration: true", "- flag: ai_agent_shadow",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}

	ps2, _ := startPhase(t, s, run, 1, task.Queued, t1.ID)
	if ps2.Created || ps2.Draft != filepath.Join(s.TaskDir(drafter.ID), "out", "GCD-42.md") || ps2.Request.Class != "large" {
		t.Errorf("P2 start = %+v", ps2.RequestStart)
	}
	prompt, err = RequestWorkPrompt(task.Claude, "demo-app", ps2.RequestStart, "")
	if err != nil || !strings.Contains(prompt, "You start once the runners of phases P1 are done") {
		t.Errorf("P2 prompt: %v\n%s", err, prompt)
	}

	rec := load(t, s)
	for _, key := range []string{"GCD-41", "GCD-42"} {
		q, err := findRequest(&rec, key)
		if err != nil || q.Status != RequestInProgress || q.Initiative != "ai-agent" || q.Route != "initiative:ai-agent" || !IsPhaseRequest(rec, *q) {
			t.Errorf("%s = %+v %v", key, q, err)
		}
	}
	if epic, _ := findRequest(&rec, "GCD-19"); epic.Status != RequestInProgress || IsPhaseRequest(rec, *epic) {
		t.Errorf("epic = %+v", epic)
	}
	if q, _ := findRequest(&rec, "GCD-42"); !strings.Contains(rec.Decisions[len(rec.Decisions)-1].Text, "request GCD-42 runs phase P2 of initiative ai-agent as "+q.LastTask()+" on branch GCD-42-ai-replies from main by Lan Pham") {
		t.Errorf("decisions: %+v", rec.Decisions[len(rec.Decisions)-3:])
	}

	// A phase's request is not started on its own.
	if _, err := startRequest(s, p, "GCD-41"); err == nil || !strings.Contains(err.Error(), "GCD-41 is a phase of initiative ai-agent: its work runs with hrk project initiative run ai-agent") {
		t.Errorf("request start of a phase: %v", err)
	}

	// Its done report moves it to in-review as any request's.
	if _, err := s.Update(t1.ID, func(x *task.Task) error { x.Status = task.Done; return nil }); err != nil {
		t.Fatal(err)
	}
	t1, _ = s.Get(t1.ID)
	if note, err := RequestWorkDone(s, t1); err != nil || !strings.Contains(note, "request GCD-41 is in review") {
		t.Errorf("done: %q %v", note, err)
	}

	// Run again: both phases are kept, nothing is laid out to spawn.
	run, err = runPhases(s, p)
	if err != nil {
		t.Fatal(err)
	}
	if run.Steps[0].Done == nil || run.Steps[1].Live == nil {
		t.Errorf("rerun steps: %+v", run.Steps)
	}
}

func TestInitiativeRunRefusals(t *testing.T) {
	s, p, dir := initiativeProject(t)
	ctx := context.Background()
	if _, err := runPhases(s, p); err == nil || !strings.Contains(err.Error(), "has no initiative ai-agent") {
		t.Errorf("no initiative: %v", err)
	}
	if _, err := openInitiative(s, p, "GCD-19", ""); err != nil {
		t.Fatal(err)
	}
	commitDeltaPack(t, dir, 1, twoPhases)
	if _, err := runPhases(s, p); err == nil || !strings.Contains(err.Error(), "the gate of initiative ai-agent is open") {
		t.Errorf("open gate: %v", err)
	}
	if _, err := decideInitiative(s, "approve"); err != nil {
		t.Fatal(err)
	}

	// The phases run from the approved pack, not a later one waiting for
	// its outcome.
	commitDeltaPack(t, dir, 2, threePhases)
	run, err := runPhases(s, p)
	if err != nil || len(run.Steps) != 2 || run.Pack.Version != 1 {
		t.Fatalf("run with v2 waiting: %+v %v", run, err)
	}

	// A scope change reopens the gate.
	if _, err := openRequest(s, p, "GCD-31", func(o *RequestOptions) { o.Class, o.Initiative = ClassScope, "ai-agent" }); err != nil {
		t.Fatal(err)
	}
	if _, err := runPhases(s, p); err == nil || !strings.Contains(err.Error(), "needs its pack approved again: scope changed by GCD-31") {
		t.Errorf("reopened: %v", err)
	}
	if _, err := SetRequest(s, "demo-app", RequestMove{Key: "GCD-31", Status: RequestRejected, Note: "not now", By: "Lan", Now: requestAt}); err != nil {
		t.Fatal(err)
	}

	// A phase ticket that is a request of another kind is refused.
	if _, err := openRequest(s, p, "GCD-42", func(o *RequestOptions) { o.Class, o.Initiative = ClassScope, "ai-agent" }); err != nil {
		t.Fatal(err)
	}
	if _, err := SetRequest(s, "demo-app", RequestMove{Key: "GCD-42", Status: RequestRejected, Note: "a phase", By: "Lan", Now: requestAt}); err != nil {
		t.Fatal(err)
	}
	if _, err := runPhases(s, p); err == nil || !strings.Contains(err.Error(), "phase P2 takes ticket GCD-42, a scope change of initiative ai-agent") {
		t.Errorf("scope ticket: %v", err)
	}

	// A project that is not live runs no initiative.
	if _, err := update(s, "demo-app", func(rec *Record) error { rec.Mode, rec.Adoption = "", nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareInitiativeRun(ctx, s, p, "ai-agent", nil, nil); err == nil || !strings.Contains(err.Error(), "is not a live project") {
		t.Errorf("not live: %v", err)
	}
}

// reviewOf records a review runner of tk, done.
func reviewOf(t *testing.T, s *state.Store, tk *task.Task) *task.Task {
	t.Helper()
	rt := &task.Task{
		Kind: "code", Agent: "codex", Title: "review of " + tk.ID, Owner: task.ProjectOwner("demo-app"), Project: "demo-app",
		Gate: task.GateAuto, Status: task.Done, After: []string{tk.ID}, Review: &task.Review{Of: tk.ID},
	}
	if err := s.Create(rt); err != nil {
		t.Fatal(err)
	}
	return rt
}

// mergePhase commits the card of phase runner tk's ticket on its branch,
// merges the branch into main and marks tk done with the request merged,
// as cleanup's hook does.
func mergePhase(t *testing.T, s *state.Store, dir string, tk *task.Task) {
	t.Helper()
	head := run(t, dir, "branch", "--show-current")
	run(t, dir, "switch", "-q", "-c", tk.Worktree.Branch, "main")
	writeFile(t, dir, (RequestLayout{}).RequestCardPath(tk.Ticket), "---\nkey: "+tk.Ticket+"\n---\n")
	run(t, dir, "add", (RequestLayout{}).RequestCardPath(tk.Ticket))
	run(t, dir, "commit", "-q", "-m", "docs(request): "+tk.Ticket+" request card")
	run(t, dir, "switch", "-q", "main")
	run(t, dir, "merge", "-q", "--no-ff", "-m", "merge "+tk.Ticket, tk.Worktree.Branch)
	run(t, dir, "switch", "-q", head)
	if _, err := s.Update(tk.ID, func(x *task.Task) error { x.Status, x.RepoRoot = task.Done, dir; return nil }); err != nil {
		t.Fatal(err)
	}
	tk, _ = s.Get(tk.ID)
	if _, err := RequestWorkDone(s, tk); err != nil {
		t.Fatal(err)
	}
	at := run(t, dir, "rev-parse", tk.Worktree.Branch)
	if !RequestWorkMerged(context.Background(), s, tk, "main", at, initiativeAt) {
		t.Fatalf("%s not merged", tk.Ticket)
	}
}

func TestCloseInitiative(t *testing.T) {
	for _, folder := range []string{"", "handbook/initiatives"} {
		t.Run("folder="+folder, func(t *testing.T) { testCloseInitiative(t, folder) })
	}
}

func testCloseInitiative(t *testing.T, folder string) {
	t.Helper()
	s, p, dir := approvedInitiative(t, folder)
	ctx := context.Background()
	closeIt := func(settle func([]*task.Task)) (InitiativeClosed, error) {
		return CloseInitiative(ctx, s, p, InitiativeCloseOptions{Slug: "ai-agent", By: "Lan Pham", Settle: settle, Now: initiativeAt.Add(time.Hour)})
	}
	if _, err := closeIt(nil); err == nil || !strings.Contains(err.Error(), "initiative ai-agent cannot close yet") ||
		!strings.Contains(err.Error(), "- P1 GCD-41: never run; run it: hrk project initiative run ai-agent") ||
		!strings.Contains(err.Error(), "- P2 GCD-42: never run") {
		t.Errorf("never run: %v", err)
	}

	// A scope change, approved in pack v2, waits on the initiative.
	if _, err := openRequest(s, p, "GCD-31", func(o *RequestOptions) { o.Class, o.Initiative = ClassScope, "ai-agent" }); err != nil {
		t.Fatal(err)
	}
	requestRunner(t, s, "GCD-31", "class -> scope", "route -> initiative:ai-agent")
	if _, err := SetRequest(s, "demo-app", RequestMove{Key: "GCD-31", Status: RequestReady, By: "Lan", Now: requestAt}); err != nil {
		t.Fatal(err)
	}
	commitDeltaPack(t, dir, 2, twoPhases+"    paths: [apps/server/src/modules/ai-agent/replies/**]\n")
	if _, err := decideInitiative(s, "approve"); err != nil {
		t.Fatal(err)
	}

	run1, err := runPhases(s, p)
	if err != nil {
		t.Fatal(err)
	}
	_, t1 := startPhase(t, s, run1, 0, task.Starting)
	_, t2 := startPhase(t, s, run1, 1, task.Queued, t1.ID)
	if _, err := s.Update(t2.ID, func(x *task.Task) error { x.Status, x.Error = task.Failed, "parent "+t1.ID+" failed"; return nil }); err != nil {
		t.Fatal(err)
	}
	mergePhase(t, s, dir, t1)
	settled := 0
	_, err = closeIt(func(runners []*task.Task) { settled = len(runners) })
	if err == nil || settled != 2 ||
		!strings.Contains(err.Error(), "- P1 GCD-41: its runner "+t1.ID+" has no review, which the phase takes (it has a migration); queue it: hrk project initiative run ai-agent") ||
		!strings.Contains(err.Error(), "- P2 GCD-42: its runner "+t2.ID+" is failed; run it again: hrk project initiative run ai-agent") {
		t.Errorf("P2 failed: %d %v", settled, err)
	}
	reviewOf(t, s, t1)
	if _, err := closeIt(nil); err == nil || strings.Contains(err.Error(), "P1 GCD-41") {
		t.Errorf("P1 reviewed: %v", err)
	}

	// Run again: P1 is kept, P2 runs again.
	run2, err := runPhases(s, p)
	if err != nil {
		t.Fatal(err)
	}
	if run2.Steps[0].Done == nil || run2.Steps[1].Ended == nil {
		t.Fatalf("rerun: %+v", run2.Steps)
	}
	_, t3 := startPhase(t, s, run2, 1, task.Starting)
	if _, err := s.Update(t3.ID, func(x *task.Task) error { x.Status = task.Done; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := closeIt(nil); err == nil || !strings.Contains(err.Error(), "- P2 GCD-42: branch GCD-42-ai-replies of "+t3.ID+" is not merged into the base yet (request in-progress)") ||
		!strings.Contains(err.Error(), "hrk project request set GCD-42 merged --by <name> --project demo-app") {
		t.Errorf("P2 not merged: %v", err)
	}
	mergePhase(t, s, dir, t3)

	// Never on the base branch.
	head := run(t, dir, "branch", "--show-current")
	run(t, dir, "switch", "-q", "main")
	run(t, dir, "merge", "-q", "--no-ff", "-m", "merge the initiative", head)
	if _, err := closeIt(nil); err == nil || !strings.Contains(err.Error(), "-c feat/GCD-19-ai-agent-close") {
		t.Errorf("close on the base: %v", err)
	}
	run(t, dir, "switch", "-q", head)

	// A phase card still holding the template's changelog line, and an
	// epic with no card anywhere, are named.
	phaseTemplate := "---\nkey: GCD-41\n---\n## Changelog line\ninternal, unless this phase changes what users see: then one sentence for them.\n"
	writeFile(t, dir, (RequestLayout{}).RequestCardPath("GCD-41"), phaseTemplate)
	run(t, dir, "add", (RequestLayout{}).RequestCardPath("GCD-41"))
	run(t, dir, "commit", "-q", "-m", "docs: card of GCD-41")
	if _, err := closeIt(nil); err == nil ||
		!strings.Contains(err.Error(), "- P1 GCD-41: its card handbook/product/requests/GCD-41.md on HEAD still holds the card template's changelog line") ||
		!strings.Contains(err.Error(), "- epic GCD-19: no card on this branch or on main, and its request runner left no draft") ||
		strings.Contains(err.Error(), "P2 GCD-42") {
		t.Errorf("template line and no epic card: %v", err)
	}
	writeFile(t, dir, (RequestLayout{}).RequestCardPath("GCD-41"), cardText("GCD-41", "internal"))
	run(t, dir, "commit", "-q", "-am", "docs: changelog line of GCD-41")
	// The epic's card is the draft its request runner wrote.
	epic := load(t, s)
	q, _ := findRequest(&epic, "GCD-19")
	writeFile(t, s.TaskDir(q.LastTask()), "out/GCD-19.md", cardText("GCD-19", "internal"))
	before := run(t, dir, "rev-parse", "HEAD")

	c, err := closeIt(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Phases, []string{"P1 GCD-41", "P2 GCD-42"}) || !slices.Equal(c.Settled, []string{"GCD-19", "GCD-31"}) || c.Commit == "" ||
		c.EpicCard != (RequestLayout{}).RequestCardPath("GCD-19") {
		t.Errorf("closed = %+v", c)
	}
	if got := run(t, dir, "show", "HEAD:"+(RequestLayout{}).RequestCardPath("GCD-19")); got != strings.TrimSpace(cardText("GCD-19", "internal")) {
		t.Errorf("epic card committed:\n%s", got)
	}
	if got := run(t, dir, "log", "-1", "--format=%s"); got != "GCD-19 docs(project): close initiative ai-agent" || run(t, dir, "rev-parse", "HEAD^") != before {
		t.Errorf("commit %q", got)
	}
	if files := run(t, dir, "show", "--name-only", "--format=", "HEAD"); strings.Contains(files, "CHANGELOG") || strings.Contains(files, "release") {
		t.Errorf("close committed %s", files)
	}
	if branches := run(t, dir, "branch", "--list", "release*"); branches != "" {
		t.Errorf("close made a release branch: %s", branches)
	}
	rec := load(t, s)
	in := rec.Initiatives[0]
	if !in.Closed.Equal(initiativeAt.Add(time.Hour)) {
		t.Errorf("closed = %v", in.Closed)
	}
	for _, key := range []string{"GCD-19", "GCD-31", "GCD-41", "GCD-42"} {
		if q, _ := findRequest(&rec, key); q.Status != RequestMerged {
			t.Errorf("%s is %s", key, q.Status)
		}
	}
	if got := rec.Decisions[len(rec.Decisions)-1].Text; got != "initiative ai-agent closed: every phase of pack v2 merged (P1 GCD-41, P2 GCD-42); merged with it: GCD-19, GCD-31; by Lan Pham" {
		t.Errorf("decision %q", got)
	}
	if snap := run(t, dir, "show", "HEAD:"+SnapshotPath); !strings.Contains(snap, "closed: 2026-12-11T11:00:00Z") || !strings.Contains(snap, "; closed 2026-12-11") {
		t.Errorf("snapshot:\n%s", snap)
	}

	// A closed initiative runs nothing more and takes no new outcome.
	if _, err := runPhases(s, p); err == nil || !strings.Contains(err.Error(), "initiative ai-agent was closed on 2026-12-11") {
		t.Errorf("run after close: %v", err)
	}
	if _, err := closeIt(nil); err == nil || !strings.Contains(err.Error(), "was closed on") {
		t.Errorf("close twice: %v", err)
	}
	if _, err := decideInitiative(s, "changes"); err == nil || !strings.Contains(err.Error(), "was closed on 2026-12-11") {
		t.Errorf("outcome after close: %v", err)
	}
	if _, err := openRequest(s, p, "GCD-50", func(o *RequestOptions) { o.Class, o.Initiative = ClassScope, "ai-agent" }); err == nil || !strings.Contains(err.Error(), "was closed on") {
		t.Errorf("scope after close: %v", err)
	}
	// Nor any other request naming it, at intake or by its route.
	for _, class := range []string{"small", "large"} {
		if _, err := openRequest(s, p, "GCD-51", func(o *RequestOptions) { o.Class, o.Initiative = class, "ai-agent" }); err == nil ||
			!strings.Contains(err.Error(), "initiative ai-agent was closed on 2026-12-11, so it runs nothing more; take GCD-51 as a request of its own") {
			t.Errorf("%s request on the closed initiative: %v", class, err)
		}
	}
	if _, err := openRequest(s, p, "GCD-52"); err != nil {
		t.Fatal(err)
	}
	requestRunner(t, s, "GCD-52")
	if _, err := SetRequest(s, "demo-app", RequestMove{Key: "GCD-52", Status: RequestReady, Class: "large", Route: "initiative:ai-agent", By: "Lan", Now: requestAt}); err == nil ||
		!strings.Contains(err.Error(), "initiative ai-agent was closed on") {
		t.Errorf("ready on the closed initiative's route: %v", err)
	}
	// A phase runner recorded after the close is refused.
	ps := PhaseStart{Slug: "ai-agent", Epic: "GCD-19", Phase: run2.Steps[1].Phase}
	if err := RecordPhaseWork(s, "demo-app", ps, &task.Task{ID: "t-late", Ticket: "GCD-42"}, ""); err == nil || !strings.Contains(err.Error(), "initiative ai-agent is no longer open") {
		t.Errorf("record after close: %v", err)
	}
	g := initiativeGate(t, s, dir)
	if g.Status() != GateClosed || g.Waiting() {
		t.Errorf("gate %s waiting %v", g.Status(), g.Waiting())
	}
}

func TestInitiativeStatusShowsThePhases(t *testing.T) {
	s, p, dir := approvedInitiative(t)
	ctx := context.Background()
	status := func() string {
		t.Helper()
		rec := load(t, s)
		st, err := ReadInitiativeStatus(ctx, dir, rec, "ai-agent")
		if err != nil {
			t.Fatal(err)
		}
		tasks, err := s.List()
		if err != nil {
			t.Fatal(err)
		}
		st.SetRunners(rec, tasks)
		return st.Text("demo-app")
	}
	if got := status(); !strings.Contains(got, "(branch GCD-41-ai-shadow-pipeline, migration, flag ai_agent_shadow) · not run\n") ||
		!strings.Contains(got, "\nnote: phase P2 (after P1) is cut from main like every phase and starts once the runner of the phase it follows is done, not merged") ||
		!strings.Contains(got, "next: its pack is approved, but the phases are cut from main, and main does not hold the approved pack handbook/product/initiatives/ai-agent/pack-v1/pack.md, which its runner reads first; merge GCD-19-ai-agent into main through its pull request") {
		t.Errorf("before run, the pack not on main:\n%s", got)
	}
	run(t, dir, "branch", "-f", "main", "HEAD")
	if got := status(); !strings.Contains(got, "next: its pack is approved; run its phases: hrk project initiative run ai-agent --project demo-app") {
		t.Errorf("before run:\n%s", got)
	}
	run1, err := runPhases(s, p)
	if err != nil {
		t.Fatal(err)
	}
	_, t1 := startPhase(t, s, run1, 0, task.Failed)
	_, t2 := startPhase(t, s, run1, 1, task.Failed, t1.ID)
	got := status()
	for _, want := range []string{
		"flag ai_agent_shadow) · " + t1.ID + " failed, request in-progress\n",
		"after P1) · " + t2.ID + " failed, request in-progress; blocked by P1, whose runner " + t1.ID + " failed: run them again with hrk project initiative run ai-agent --project demo-app\n",
		"next: phase P1 (" + t1.ID + " failed), P2 (" + t2.ID + " failed) ended without done, which blocks the phases after it; run them again: hrk project initiative run ai-agent --project demo-app",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, got)
		}
	}
	// project status names the phase that failed and how to run it again.
	rec := load(t, s)
	tasks, _ := s.List()
	r := Status(&rec, p, tasks, initiativeAt)
	r.Initiatives = InitiativeGates(ctx, dir, rec)
	if next := r.Next(); !strings.Contains(next, "a phase of initiative ai-agent, ended failed") || !strings.Contains(next, "hrk project initiative run ai-agent --project demo-app") {
		t.Errorf("project status next: %s", next)
	}
}

func TestRecordRefusesAClosedInitiativeThatIsNotApproved(t *testing.T) {
	rec := NewRecord("demo-app")
	rec.Initiatives = []Initiative{{Slug: "ai-agent", Epic: "GCD-19", Closed: initiativeAt}}
	if err := rec.Validate(); err == nil || !strings.Contains(err.Error(), "initiative ai-agent is closed, so its gate is approved") {
		t.Errorf("validate: %v", err)
	}
	rec.Initiatives[0].Gate = Gate{Status: GateApproved, Version: "v1"}
	if err := rec.Validate(); err != nil {
		t.Errorf("validate: %v", err)
	}
}

func TestCheckPhaseRequest(t *testing.T) {
	ph := Phase{ID: "P2", Ticket: "GCD-42"}
	in := Initiative{Slug: "ai-agent", Epic: "GCD-19"}
	work := &task.Task{ID: "tw", Project: "demo-app", Ticket: "GCD-42", Status: task.Done}
	phase := phaseRunner(phaseList[1], task.Failed, "GCD-42-replies", true)
	drafter := &task.Task{ID: "td", Project: "demo-app", Ticket: "GCD-42", Stage: RequestStage, Status: task.Done}
	get := listedTask([]*task.Task{work, phase, drafter})
	route := routeInitiative + "ai-agent"
	for _, c := range []struct {
		name  string
		q     Request
		claim string
		want  string
	}{
		{"none", Request{Key: "GCD-1"}, "", ""},
		{"ready", Request{Key: "GCD-42", Status: RequestReady, Tasks: []string{drafter.ID}}, "", ""},
		{"another initiative", Request{Key: "GCD-42", Status: RequestReady, Initiative: "billing", Route: routeInitiative + "billing"}, "", "phase P2 takes ticket GCD-42, a request of initiative billing"},
		{"scope", Request{Key: "GCD-42", Status: RequestReady, Class: ClassScope}, "", "a scope change of initiative -"},
		{"merged", Request{Key: "GCD-42", Status: RequestMerged}, "", "whose request is merged with no runner of this phase"},
		{"released", Request{Key: "GCD-42", Status: RequestReleased}, "", "whose request is released"},
		{"rejected", Request{Key: "GCD-42", Status: RequestRejected}, "", "which the user rejected; make it ready first"},
		{"starting", Request{Key: "GCD-42", Status: RequestReady, Starting: "c1"}, "", "another start of GCD-42 (hrk project request start or initiative run) is under way"},
		{"own claim", Request{Key: "GCD-42", Status: RequestReady, Starting: "c1"}, "c1", ""},
		{
			"work of its own in review",
			Request{Key: "GCD-42", Status: RequestInReview, Class: "small", Route: RouteFix, Tasks: []string{drafter.ID, work.ID}},
			"",
			"phase P2 takes ticket GCD-42, whose request has work of its own: runner tw, done; give the phase a ticket of its own in a new pack",
		},
		{"work of its own, backlog", Request{Key: "GCD-42", Status: RequestBacklog, Tasks: []string{work.ID}}, "", "has work of its own: runner tw"},
		{
			"in progress with no phase runner",
			Request{Key: "GCD-42", Status: RequestInProgress, Tasks: []string{drafter.ID}},
			"",
			"whose request is in-progress with work that is not a phase's",
		},
		{"the phase's own", Request{Key: "GCD-42", Status: RequestInProgress, Initiative: "ai-agent", Route: route, Tasks: []string{phase.ID}}, "", ""},
	} {
		rec := Record{Name: "demo-app", Requests: []Request{c.q}, Initiatives: []Initiative{in}}
		err := checkPhaseRequest(rec, in, ph, c.claim, get)
		if (c.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestInitiativeRunLeavesARequestWithWorkOfItsOwn(t *testing.T) {
	s, p, _ := approvedInitiative(t)
	work := &task.Task{
		Kind: "code", Agent: "claude", Title: "GCD-42", Owner: task.ProjectOwner("demo-app"), Project: "demo-app",
		Ticket: "GCD-42", Gate: task.GateAuto, Status: task.Done, UseWorktree: true,
		Worktree: &task.Worktree{Branch: "fix/GCD-42-own", Base: "main"},
	}
	if err := s.Create(work); err != nil {
		t.Fatal(err)
	}
	if _, err := update(s, "demo-app", func(rec *Record) error {
		rec.Requests = append(rec.Requests, Request{Key: "GCD-42", Class: "small", Route: RouteFix, Status: RequestInReview, Branch: "fix/GCD-42-own", Tasks: []string{work.ID}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := runPhases(s, p); err == nil || !strings.Contains(err.Error(), "phase P2 takes ticket GCD-42, whose request has work of its own: runner "+work.ID+", done") {
		t.Fatalf("run over a request in review: %v", err)
	}
	rec := load(t, s)
	if q, _ := findRequest(&rec, "GCD-42"); q.Status != RequestInReview || q.Route != RouteFix || q.Branch != "fix/GCD-42-own" || !slices.Equal(q.Tasks, []string{work.ID}) {
		t.Errorf("request changed: %+v", q)
	}
}

func TestStartPhaseClaimsTheRequest(t *testing.T) {
	s, p, _ := approvedInitiative(t)
	draftRequest(t, s, p, "GCD-42", draftedCard("GCD-42", "src/chat/replies.ts"), "class -> medium", "route -> code+review")
	run, err := runPhases(s, p)
	if err != nil {
		t.Fatal(err)
	}
	claimOf := func() string {
		rec := load(t, s)
		q, _ := findRequest(&rec, "GCD-42")
		return q.Starting
	}
	ps, err := StartPhase(s, "demo-app", run, run.Steps[1], "Lan", initiativeAt)
	if err != nil || claimOf() == "" {
		t.Fatalf("claim %q: %v", claimOf(), err)
	}
	// request start and a second run cannot start it meanwhile.
	if _, err := StartPhase(s, "demo-app", run, run.Steps[1], "Lan", initiativeAt); err == nil || !strings.Contains(err.Error(), "another start of GCD-42") {
		t.Errorf("second start: %v", err)
	}
	if _, err := StartRequest(context.Background(), s, p, RequestStartOptions{Key: "GCD-42", Branch: "feat/GCD-42-replies", By: "Lan", Now: requestAt}); err == nil || !strings.Contains(err.Error(), "starting GCD-42") {
		t.Errorf("request start meanwhile: %v", err)
	}
	// A spawn that failed takes the claim back.
	if err := UndoPhaseStart(s, "demo-app", ps); err != nil || claimOf() != "" {
		t.Fatalf("undo: %q %v", claimOf(), err)
	}
	// The record of the runner releases it.
	_, tk := startPhase(t, s, run, 1, task.Queued)
	rec := load(t, s)
	if q, _ := findRequest(&rec, "GCD-42"); q.Starting != "" || q.Status != RequestInProgress || q.LastTask() != tk.ID {
		t.Errorf("recorded: %+v", q)
	}
	// A new request has nothing to claim.
	if ps, err := StartPhase(s, "demo-app", run, run.Steps[0], "Lan", initiativeAt); err != nil || !ps.Created || ps.token != "" {
		t.Errorf("new request: %+v %v", ps, err)
	}
}

func TestPlanPhasesRefusesAChangedPhase(t *testing.T) {
	changed := func(status task.Status, mutate func(n *task.Node)) *task.Task {
		tk := phaseRunner(phaseList[0], status, "GCD-41-shadow", true)
		mutate(tk.Node)
		return tk
	}
	noMigration := func(n *task.Node) { n.Migration = false }
	retitled := func(n *task.Node) { n.Title = "Old title" }
	if _, err := planPhases([]*task.Task{changed(task.Done, noMigration)}, "GCD-41-shadow"); err == nil ||
		!strings.Contains(err.Error(), "the approved pack changed phase P1 GCD-41 (its migration from false to true) after its runner t-P1-done finished: give the changed work a phase with a ticket and a branch of its own") {
		t.Errorf("done: %v", err)
	}
	if _, err := planPhases([]*task.Task{changed(task.Running, retitled)}, "GCD-41-shadow"); err == nil ||
		!strings.Contains(err.Error(), `t-P1-running runs phase P1 GCD-41, but the approved pack changed it (its title from "Old title" to "Shadow pipeline"): stop it (hrk stop t-P1-running)`) {
		t.Errorf("running: %v", err)
	}
	waiting := changed(task.Queued, noMigration)
	waiting.Worktree.BranchCreated = new(false)
	steps, err := planPhases([]*task.Task{waiting})
	if err != nil || steps[0].Replace != waiting {
		t.Errorf("waiting: %+v %v", steps, err)
	}
	// A phase that ran again after a failure is compared no more.
	if steps, err := planPhases([]*task.Task{changed(task.Failed, noMigration)}, "GCD-41-shadow"); err != nil || steps[0].Ended == nil {
		t.Errorf("failed: %+v %v", steps, err)
	}
}

// onePhase is twoPhases without P2.
const onePhase = `phases:
  - id: P1
    ticket: GCD-41
    title: Shadow pipeline, no replies to customers
    dependsOn: []
    branch: GCD-41-ai-shadow-pipeline
    paths: [apps/server/src/modules/ai-agent/**]
    migration: true
    flag: ai_agent_shadow
`

func TestCloseRefusesAPhaseThePackDropped(t *testing.T) {
	s, p, dir := approvedInitiative(t)
	run1, err := runPhases(s, p)
	if err != nil {
		t.Fatal(err)
	}
	_, t1 := startPhase(t, s, run1, 0, task.Starting)
	_, t2 := startPhase(t, s, run1, 1, task.Running, t1.ID)
	// Pack v2 drops P2 while its runner works.
	commitDeltaPack(t, dir, 2, onePhase)
	if _, err := decideInitiative(s, "approve"); err != nil {
		t.Fatal(err)
	}
	mergePhase(t, s, dir, t1)
	reviewOf(t, s, t1)
	report := func() Report {
		rec := load(t, s)
		return Report{Name: "demo-app", Record: &rec, Initiatives: []InitiativeGate{initiativeGate(t, s, dir)}}
	}
	dropped := "- GCD-42: a phase the approved pack no longer holds, request in-progress, its runner " + t2.ID + " still at work; stop it (hrk stop " + t2.ID +
		"), then record where the request stands: hrk project request set GCD-42 backlog|rejected --project demo-app, or merged once its branch is merged"
	closeIt := func() (InitiativeClosed, error) {
		return CloseInitiative(context.Background(), s, p, InitiativeCloseOptions{Slug: "ai-agent", By: "Lan Pham", Now: initiativeAt.Add(time.Hour)})
	}
	if _, err := closeIt(); err == nil || !strings.Contains(err.Error(), dropped) || strings.Contains(err.Error(), "P1 GCD-41") {
		t.Errorf("close: %v", err)
	}
	if _, err := runPhases(s, p); err == nil || !strings.Contains(err.Error(), "initiative ai-agent cannot run while phases its approved pack v2 no longer holds are unfinished:\n"+dropped) {
		t.Errorf("run: %v", err)
	}
	if next := report().initiativeNext(); next != "" {
		t.Errorf("next with a dropped phase at work: %q", next)
	}
	// Stopped and rejected, it no longer holds the initiative.
	if _, err := s.Update(t2.ID, func(x *task.Task) error { x.Status = task.Stopped; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := closeIt(); err == nil || !strings.Contains(err.Error(), "- GCD-42: a phase the approved pack no longer holds, request in-progress; record where") {
		t.Errorf("close with the runner stopped: %v", err)
	}
	if _, err := SetRequest(s, "demo-app", RequestMove{Key: "GCD-42", Status: RequestRejected, Note: "dropped from the pack", By: "Lan", Now: requestAt}); err != nil {
		t.Fatal(err)
	}
	if next := report().initiativeNext(); !strings.Contains(next, "every phase request of initiative ai-agent is merged: close it") {
		t.Errorf("next: %q", next)
	}
	commitCard(t, dir, "GCD-19", "internal")
	if c, err := closeIt(); err != nil || !slices.Equal(c.Phases, []string{"P1 GCD-41"}) || c.EpicCard != "" {
		t.Errorf("close: %+v %v", c, err)
	}
}

func TestInitiativeNextCountsTheApprovedPhases(t *testing.T) {
	s, p, dir := approvedInitiative(t)
	next := func() string {
		rec := load(t, s)
		return Report{Name: "demo-app", Record: &rec, Initiatives: []InitiativeGate{initiativeGate(t, s, dir)}}.initiativeNext()
	}
	if got := next(); !strings.Contains(got, "run its phases: hrk project initiative run ai-agent") {
		t.Errorf("before the run: %q", got)
	}
	// A run that stopped after P1: P1 merged, P2 never started.
	run, err := runPhases(s, p)
	if err != nil {
		t.Fatal(err)
	}
	_, t1 := startPhase(t, s, run, 0, task.Starting)
	mergePhase(t, s, dir, t1)
	if got := next(); got != "" {
		t.Errorf("with P2 never run: %q", got)
	}
}

func TestInitiativeRunRefusesAMissingApprovedPack(t *testing.T) {
	s, p, dir := approvedInitiative(t)
	run(t, dir, "rm", "-q", "-r", InitiativePackDir("ai-agent", 1))
	run(t, dir, "commit", "-q", "-m", "drop the pack")
	if _, err := runPhases(s, p); err == nil || !strings.Contains(err.Error(), "initiative ai-agent pack v1 is no longer committed at handbook/product/initiatives/ai-agent/pack-v1, so its approval no longer holds") {
		t.Errorf("missing pack: %v", err)
	}
}

// A phase card the base holds with the template's line is fixed after the
// base is merged in, never by a second copy on this branch.
func TestPhaseCardsUnfilledOnTheBase(t *testing.T) {
	_, _, dir := approvedInitiative(t)
	head := run(t, dir, "branch", "--show-current")
	run(t, dir, "switch", "-q", "main")
	writeFile(t, dir, (RequestLayout{}).RequestCardPath("GCD-41"), "---\nkey: GCD-41\n---\n## Changelog line\ninternal, unless this phase changes what users see: then one sentence for them.\n")
	run(t, dir, "add", (RequestLayout{}).RequestCardPath("GCD-41"))
	run(t, dir, "commit", "-q", "-m", "docs: card of GCD-41")
	run(t, dir, "switch", "-q", head)
	r := InitiativeRun{Base: "main", Pack: DeltaPack{Phases: []Phase{{ID: "P1", Ticket: "GCD-41"}, {ID: "P2", Ticket: "GCD-42"}}}}
	lookup := newRequestCards(t.Context(), dir, r.Requests, r.Base)
	lines := phaseCardsUnfilled(t.Context(), lookup, r, Record{})
	if len(lines) != 1 || !strings.Contains(lines[0], "- P1 GCD-41: its card handbook/product/requests/GCD-41.md on main still holds the card template's changelog line; merge main into this branch, then write") {
		t.Errorf("lines %q", lines)
	}
}
