package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// phasesPack is pack v1 of initiative ai-agent: P1 with a migration, P2
// after it, and P3 on its own.
const phasesPack = "---\ninitiative: ai-agent\nepic: GCD-19\nversion: 1\nbuilt-on: abc123\n---\n## Summary\nAI agent.\n\n## Phases\n```yaml\nphases:\n" +
	"  - id: P1\n    ticket: GCD-41\n    title: Shadow pipeline\n    dependsOn: []\n    branch: GCD-41-ai-shadow\n    migration: true\n" +
	"  - id: P2\n    ticket: GCD-42\n    title: Replies behind the flag\n    dependsOn: [P1]\n    branch: GCD-42-ai-replies\n" +
	"  - id: P3\n    ticket: GCD-43\n    title: Agent dashboard\n    dependsOn: []\n    branch: GCD-43-ai-dashboard\n" +
	"```\n"

// approvedPhases is liveRunner with request GCD-19 ready on route
// initiative:ai-agent and pack v1 of its initiative committed and approved.
func approvedPhases(t *testing.T, folders ...string) (*runner.Runner, string) {
	t.Helper()
	return approvedPack(t, phasesPack, folders...)
}

// approvedPack is approvedPhases for the pack markdown pack.
func approvedPack(t *testing.T, pack string, folders ...string) (*runner.Runner, string) {
	t.Helper()
	r, dir := liveRunner(t)
	packFile := project.InitiativePackDir("ai-agent", 1) + "/pack.md"
	if len(folders) > 0 && folders[0] != "" {
		if _, err := runCLI("project", "process", "set", "--project", "demo-app", "files.initiatives="+folders[0]); err != nil {
			t.Fatal(err)
		}
		packFile = folders[0] + "/ai-agent-pack-v1.md"
	}
	r.StartAfter = func(string) error { return nil }
	o := stageRun{Project: "demo-app", Cwd: t.TempDir(), Warn: func(string) {}}
	draftedRequest(t, r, "GCD-19", nil, "class -> large", "route -> initiative:ai-agent")
	if _, err := runCLI("project", "request", "set", "GCD-19", "ready", "--project", "demo-app", "--by", "Lan"); err != nil {
		t.Fatal(err)
	}
	if err := packInitiative(t.Context(), &bytes.Buffer{}, r, o, project.InitiativePackOptions{Key: "GCD-19"}); err != nil {
		t.Fatal(err)
	}
	commitFiles(t, dir, map[string]string{packFile: pack})
	tasks, err := r.Store.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Store.Update(tasks[len(tasks)-1].ID, func(x *task.Task) error { x.Status = task.Done; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI("project", "initiative", "approve", "ai-agent", "--project", "demo-app", "--by", "Sun"); err != nil {
		t.Fatal(err)
	}
	return r, dir
}

// phaseTasks returns the latest phase runner of each ticket, and every
// task.
func phaseTasks(t *testing.T, r *runner.Runner) (map[string]*task.Task, []*task.Task) {
	t.Helper()
	tasks, err := r.Store.List()
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]*task.Task{}
	for _, tk := range tasks {
		if project.PhaseRunner(tk) {
			by[tk.Ticket] = tk
		}
	}
	return by, tasks
}

func TestProjectInitiativeRun(t *testing.T) {
	for _, folder := range []string{"", "handbook/initiatives", "docs/initiatives", "handbook/đề-xuất"} {
		t.Run("folder="+folder, func(t *testing.T) { testProjectInitiativeRun(t, folder) })
	}
}

func testProjectInitiativeRun(t *testing.T, folder string) {
	t.Helper()
	r, dir := approvedPhases(t, folder)
	packFile := project.InitiativePackDir("ai-agent", 1) + "/pack.md"
	cards := project.RequestsDir
	if folder != "" {
		packFile = folder + "/ai-agent-pack-v1.md"
		cards = "handbook/requests"
		if _, err := runCLI("project", "process", "set", "--project", "demo-app", "files.requests="+cards); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	o := stageRun{Project: "demo-app", Cwd: t.TempDir(), Warn: func(string) {}}
	run := func(dryRun bool) error {
		out.Reset()
		return runInitiative(t.Context(), &out, r, o, nil, "ai-agent", "Lan", dryRun)
	}

	// The phases are cut from main, which lacks the approved pack: run
	// refuses with the merge to make, and a dry run warns.
	_, before := phaseTasks(t, r)
	if err := run(false); err == nil || !strings.Contains(err.Error(), "initiative ai-agent cannot run: each phase is cut from main, and main does not hold the approved pack "+
		packFile+", which its runner reads first; merge chore/adopt into main through its pull request") {
		t.Fatalf("run without the pack on main: %v", err)
	}
	if err := run(true); err != nil || !strings.Contains(out.String(), "warning: run would refuse now: each phase is cut from main, and main does not hold") {
		t.Fatalf("dry run without the pack on main: %v\n%s", err, out.String())
	}
	gitIn(t, dir, "branch", "-f", "main", "HEAD")

	// A dry run prints the waves and starts nothing.
	if err := run(true); err != nil {
		t.Fatal(err)
	}
	want := "initiative ai-agent of demo-app: approved pack " + packFile + ", phases cut from main\n" +
		"wave 1:\n" +
		"  P1 GCD-41 Shadow pipeline: starts on GCD-41-ai-shadow from main, reviewed (it has a migration), commits card " + cards + "/GCD-41.md\n" +
		"  P3 GCD-43 Agent dashboard: starts on GCD-43-ai-dashboard from main, no review, commits card " + cards + "/GCD-43.md\n" +
		"wave 2:\n" +
		"  P2 GCD-42 Replies behind the flag: starts on GCD-42-ai-replies from main after P1, no review, commits card " + cards + "/GCD-42.md\n" +
		"note: phase P2 (after P1) is cut from main like every phase and starts once the runner of the phase it follows is done, not merged, so its branch lacks that phase's code; " +
		"when it builds on that code, merge the earlier phase into main, then have its runner merge main into its branch (hrk send <task> \"merge main\")\n" +
		"dry run: nothing was started or recorded\n"
	if out.String() != want {
		t.Fatalf("dry run:\n%s\nwant\n%s", out.String(), want)
	}
	if _, after := phaseTasks(t, r); len(after) != len(before) {
		t.Fatalf("the dry run spawned %d task(s)", len(after)-len(before))
	}

	if err := run(false); err != nil {
		t.Fatal(err)
	}
	by, tasks := phaseTasks(t, r)
	p1, p2, p3 := by["GCD-41"], by["GCD-42"], by["GCD-43"]
	if p1 == nil || p2 == nil || p3 == nil {
		t.Fatalf("phase runners: %+v", by)
	}
	for _, c := range []struct {
		tk            *task.Task
		branch, after string
	}{{p1, "GCD-41-ai-shadow", ""}, {p2, "GCD-42-ai-replies", p1.ID}, {p3, "GCD-43-ai-dashboard", ""}} {
		if c.tk.Kind != "code" || c.tk.Stage != "" || !c.tk.UseWorktree || c.tk.Worktree.Branch != c.branch || c.tk.Worktree.Base != "main" ||
			strings.Join(c.tk.After, ",") != c.after || c.tk.Node == nil || c.tk.Node.Type != project.NodePhase {
			t.Errorf("phase runner %+v %+v %+v", c.tk, c.tk.Worktree, c.tk.Node)
		}
	}
	review := tasks[slices.IndexFunc(tasks, func(x *task.Task) bool { return x.Review != nil && x.Review.Of == p1.ID })]
	if !strings.Contains(p1.Prompt, "This request is phase P1 of initiative ai-agent") || strings.Contains(p3.Prompt, "independent review") ||
		!strings.Contains(p1.Prompt, "git add -- "+cards+"/GCD-41.md") ||
		!strings.Contains(p2.Prompt, "You start once the runners of phases P1 are done, not once their work is merged: your branch is cut from main, so it does not hold their work until the user merges it into main.") {
		t.Errorf("prompts:\n%s\n---\n%s\n---\n%s", p1.Prompt, p2.Prompt, p3.Prompt)
	}
	for _, line := range []string{
		"phase P1 GCD-41 of ai-agent is in-progress: code runner " + p1.ID + " on branch GCD-41-ai-shadow from main, reviewed (it has a migration); it commits the card as " + cards + "/GCD-41.md first",
		"phase P2 GCD-42 of ai-agent is in-progress: code runner " + p2.ID + " on branch GCD-42-ai-replies from main, after " + p1.ID + ", no review",
		"initiative ai-agent of demo-app runs 3 phase runner(s)",
	} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("output lacks %q:\n%s", line, out.String())
		}
	}
	rec, err := project.Load(r.Store, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range rec.Requests {
		switch q.Key {
		case "GCD-41", "GCD-42", "GCD-43":
			if q.Status != project.RequestInProgress || q.Route != "initiative:ai-agent" || q.LastTask() != by[q.Key].ID {
				t.Errorf("request %+v", q)
			}
		case "GCD-19":
			if q.Status != project.RequestInProgress {
				t.Errorf("epic %+v", q)
			}
		}
	}
	if !slices.ContainsFunc(rec.Decisions, func(d project.Decision) bool {
		return d.Text == "request GCD-41 runs phase P1 of initiative ai-agent as "+p1.ID+" on branch GCD-41-ai-shadow from main, reviewed by "+review.ID+" (it has a migration) by Lan"
	}) {
		t.Errorf("decisions: %+v", rec.Decisions)
	}

	// A small request runs alongside the phases.
	draftedRequest(t, r, "GCD-25", []string{"src/chat/list.ts"}, "class -> small", "route -> fix")
	if err := startRequestWork(t.Context(), &out, r, o, project.RequestStartOptions{Key: "GCD-25"}, ""); err != nil {
		t.Fatalf("a small request beside the phases: %v", err)
	}

	// Run again: nothing is spawned twice.
	_, before = phaseTasks(t, r)
	if err := run(false); err != nil {
		t.Fatal(err)
	}
	if _, after := phaseTasks(t, r); len(after) != len(before) || !strings.Contains(out.String(), "no phase of ai-agent failed or is missing; nothing to run again") ||
		!strings.Contains(out.String(), "kept P2 GCD-42: "+p2.ID+" is queued") {
		t.Fatalf("idempotent run spawned %d task(s):\n%s", len(after)-len(before), out.String())
	}

	// P1 fails: what waits on it fails too, and status says P2 is blocked.
	if _, err := r.Store.Update(p1.ID, func(x *task.Task) error { x.Status = task.Failed; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Store.Update(p2.ID, func(x *task.Task) error { x.Status = task.Queued; return nil }); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{p2.ID, review.ID} {
		if err := r.Settle(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	got, err := runCLI("project", "initiative", "status", "ai-agent", "--project", "demo-app")
	if err != nil || !strings.Contains(got, "- P1 GCD-41 Shadow pipeline (branch GCD-41-ai-shadow, migration) · "+p1.ID+" failed, request in-progress\n") ||
		!strings.Contains(got, "after P1) · "+p2.ID+" failed, request in-progress; blocked by P1, whose runner "+p1.ID+" failed: run them again with hrk project initiative run ai-agent --project demo-app") ||
		!strings.Contains(got, "next: phase P1 ("+p1.ID+" failed), P2 ("+p2.ID+" failed) ended without done") {
		t.Fatalf("status: %q %v", got, err)
	}
	if err := run(true); err != nil || !strings.Contains(out.String(), "  P1 GCD-41 Shadow pipeline: runs again after "+p1.ID+" failed, starts on GCD-41-ai-shadow from main, reviewed") ||
		!strings.Contains(out.String(), "  P3 GCD-43 Agent dashboard: kept, "+p3.ID+" is starting") {
		t.Fatalf("dry run after a failure: %v\n%s", err, out.String())
	}
	if err := run(false); err != nil {
		t.Fatal(err)
	}
	again, _ := phaseTasks(t, r)
	if again["GCD-41"].ID == p1.ID || again["GCD-42"].ID == p2.ID || again["GCD-43"].ID != p3.ID ||
		again["GCD-41"].Worktree.Base != "main" || again["GCD-42"].Worktree.Base != "main" ||
		!slices.Equal(again["GCD-42"].After, []string{again["GCD-41"].ID}) {
		t.Fatalf("run again: %+v", again)
	}
	if !strings.Contains(out.String(), "phase P1 GCD-41 runs again: "+p1.ID+" failed") || !strings.Contains(out.String(), "phase P2 GCD-42 runs again: "+p2.ID+" failed (") {
		t.Errorf("output:\n%s", out.String())
	}

	// close is refused until every phase is merged, then commits the
	// records without a release branch or a changelog entry.
	got, err = runCLI("project", "initiative", "close", "ai-agent", "--project", "demo-app", "--by", "Lan")
	if err == nil || !strings.Contains(err.Error(), "initiative ai-agent cannot close yet") || !strings.Contains(err.Error(), "- P3 GCD-43: its runner "+p3.ID+" is starting") {
		t.Fatalf("close too early: %q %v", got, err)
	}
	head := gitIn(t, dir, "branch", "--show-current")
	for _, tk := range again {
		gitIn(t, dir, "switch", "-q", "-c", tk.Worktree.Branch, "main")
		rel := cards + "/" + tk.Ticket + ".md"
		_, commands, found := strings.Cut(tk.Prompt, "Otherwise run: ")
		copyCard, _, finished := strings.Cut(commands, ". The request layout")
		if !found || !finished {
			t.Fatalf("no card copy command in %s's prompt", tk.Ticket)
		}
		cmd := exec.Command("sh", "-c", copyCard)
		cmd.Dir = dir
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("copy phase card: %s %v", output, err)
		}
		full := filepath.Join(dir, rel)
		data, err := os.ReadFile(full)
		if err != nil {
			t.Fatal(err)
		}
		card := strings.Replace(string(data), "internal, unless this phase changes what users see: then one sentence for them.", "internal", 1)
		if err := os.WriteFile(full, []byte(card), 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, dir, "add", "--", rel)
		if got := gitIn(t, dir, "diff", "--cached", "--name-only"); got != rel {
			t.Fatalf("staged %q, want %s", got, rel)
		}
		gitIn(t, dir, "commit", "-qm", "docs: "+tk.Ticket+" card")
		gitIn(t, dir, "switch", "-q", "main")
		gitIn(t, dir, "merge", "-q", "--no-ff", "-m", "merge "+tk.Ticket, tk.Worktree.Branch)
		if _, err := r.Store.Update(tk.ID, func(x *task.Task) error {
			x.Status, x.Worktree.BranchCreated = task.Done, new(true)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, dir, "update-ref", "refs/remotes/origin/main", "main")
	gitIn(t, dir, "switch", "-q", head)
	got, err = runCLI("project", "initiative", "close", "ai-agent", "--project", "demo-app", "--by", "Lan")
	if err != nil || !strings.Contains(got, "initiative ai-agent of demo-app is closed: P1 GCD-41, P2 GCD-42, P3 GCD-43 merged; GCD-19 merged with it") ||
		!strings.Contains(got, "no release branch and no changelog entry") {
		t.Fatalf("close: %q %v", got, err)
	}
	if branches := gitIn(t, dir, "branch", "--list", "release*"); branches != "" {
		t.Errorf("close made a release branch: %s", branches)
	}
	if card := gitIn(t, dir, "show", "HEAD:"+cards+"/GCD-19.md"); !strings.Contains(card, "key: GCD-19") {
		t.Errorf("close did not commit the epic card to %s", cards)
	}
	if files := gitIn(t, dir, "show", "--name-only", "--format=", "HEAD"); strings.Contains(files, "CHANGELOG") {
		t.Errorf("close committed %s", files)
	}
	got, err = runCLI("project", "status", "demo-app")
	if err != nil || !strings.Contains(got, "initiatives: ai-agent GCD-19 closed pack v1") {
		t.Fatalf("status: %q %v", got, err)
	}
	if err := run(false); err == nil || !strings.Contains(err.Error(), "initiative ai-agent was closed on") {
		t.Errorf("run after close: %v", err)
	}
	snap := r.Snapshot
	s, err := snap()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range runner.CheckInvariants(s) {
		if v.Rule == "initiative-phase-runs-once" {
			t.Errorf("invariant: %v", v)
		}
	}
}

func TestProjectInitiativeRunQueuesAMissingReview(t *testing.T) {
	r, dir := approvedPhases(t)
	gitIn(t, dir, "branch", "-f", "main", "HEAD")
	var out bytes.Buffer
	var warnings []string
	o := stageRun{Project: "demo-app", Cwd: t.TempDir(), Warn: func(w string) { warnings = append(warnings, w) }}
	run := func(dryRun bool) error {
		out.Reset()
		return runInitiative(t.Context(), &out, r, o, nil, "ai-agent", "Lan", dryRun)
	}
	reviews := func(id string) int {
		_, tasks := phaseTasks(t, r)
		n := 0
		for _, tk := range tasks {
			if tk.Review != nil && tk.Review.Of == id {
				n++
			}
		}
		return n
	}

	// The review of P1 cannot be queued: the phase runs, with a warning.
	r.Config.Review.Agent = "no such agent"
	if err := run(false); err != nil {
		t.Fatal(err)
	}
	p1 := func() *task.Task { by, _ := phaseTasks(t, r); return by["GCD-41"] }()
	if reviews(p1.ID) != 0 || !slices.ContainsFunc(warnings, func(w string) bool {
		return strings.HasPrefix(w, "warning: "+p1.ID+" started, but its review could not be queued: review agent:")
	}) {
		t.Fatalf("warnings %q", warnings)
	}

	// The next run keeps P1 and queues its review, once.
	r.Config.Review.Agent = ""
	if err := run(true); err != nil || !strings.Contains(out.String(), "  P1 GCD-41 Shadow pipeline: kept, "+p1.ID+" is starting, its review is missing: run queues it (it has a migration)\n") {
		t.Fatalf("dry run: %v\n%s", err, out.String())
	}
	if err := run(false); err != nil {
		t.Fatal(err)
	}
	if reviews(p1.ID) != 1 || !strings.Contains(out.String(), "phase P1 GCD-41 takes a review (it has a migration), and "+p1.ID+" has none: queuing it\n") {
		t.Fatalf("reviews %d:\n%s", reviews(p1.ID), out.String())
	}
	rec, err := project.Load(r.Store, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(rec.Decisions, func(d project.Decision) bool {
		return strings.HasPrefix(d.Text, "request GCD-41: review ") && strings.HasSuffix(d.Text, " queued for runner "+p1.ID+" of phase P1 of initiative ai-agent (it has a migration) by Lan")
	}) {
		t.Errorf("decisions: %+v", rec.Decisions)
	}
	if err := run(false); err != nil || reviews(p1.ID) != 1 {
		t.Errorf("third run: %d reviews, %v", reviews(p1.ID), err)
	}
}

// agentOf is the normalized form of an agent spec, as a task records it.
func agentOf(t *testing.T, spec string) string {
	t.Helper()
	s, err := task.ParseAgentSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	return s.String()
}

func TestProjectInitiativeRunAgents(t *testing.T) {
	const (
		yamlAgent = "claude:claude-opus-5-5:high"
		plain     = "claude:claude-haiku-5-5:low"
		flagAgent = "claude:claude-sonnet-5-5:max"
		yamlOnP2  = "    dependsOn: [P1]\n    branch: GCD-42-ai-replies\n    agent: " + yamlAgent + "\n"
		packWith  = "    dependsOn: [P1]\n    branch: GCD-42-ai-replies\n"
	)
	pack := func(replacement string) string { return strings.Replace(phasesPack, packWith, replacement, 1) }
	start := func(t *testing.T, packMd string, flags ...string) (*runner.Runner, string, error) {
		t.Helper()
		r, dir := approvedPack(t, packMd)
		gitIn(t, dir, "branch", "-f", "main", "HEAD")
		var out bytes.Buffer
		o := stageRun{Project: "demo-app", Cwd: t.TempDir(), Warn: func(string) {}}
		err := runInitiative(t.Context(), &out, r, o, flags, "ai-agent", "Lan", false)
		return r, out.String(), err
	}
	agents := func(t *testing.T, r *runner.Runner) map[string]string {
		by, _ := phaseTasks(t, r)
		return map[string]string{"P1": by["GCD-41"].Agent, "P2": by["GCD-42"].Agent, "P3": by["GCD-43"].Agent}
	}
	def := func(t *testing.T, r *runner.Runner) string { return agentOf(t, r.Config.Kinds["code"].Agent) }

	t.Run("kind default without any agent", func(t *testing.T) {
		r, _, err := start(t, phasesPack)
		if err != nil {
			t.Fatal(err)
		}
		d := def(t, r)
		if got := agents(t, r); got["P1"] != d || got["P2"] != d || got["P3"] != d {
			t.Fatalf("agents %v, want %s", got, d)
		}
	})
	t.Run("pack agent applies to its phase only", func(t *testing.T) {
		r, _, err := start(t, pack(yamlOnP2))
		if err != nil {
			t.Fatal(err)
		}
		d := def(t, r)
		if got := agents(t, r); got["P1"] != d || got["P2"] != agentOf(t, yamlAgent) || got["P3"] != d {
			t.Fatalf("agents %v", got)
		}
	})
	t.Run("plain spec covers every phase without its own", func(t *testing.T) {
		r, _, err := start(t, pack(yamlOnP2), plain)
		if err != nil {
			t.Fatal(err)
		}
		if got := agents(t, r); got["P1"] != agentOf(t, plain) || got["P2"] != agentOf(t, yamlAgent) || got["P3"] != agentOf(t, plain) {
			t.Fatalf("agents %v", got)
		}
	})
	t.Run("per-phase flag wins over the pack and the plain spec", func(t *testing.T) {
		r, _, err := start(t, pack(yamlOnP2), plain, "P2="+flagAgent, "P3="+flagAgent)
		if err != nil {
			t.Fatal(err)
		}
		if got := agents(t, r); got["P1"] != agentOf(t, plain) || got["P2"] != agentOf(t, flagAgent) || got["P3"] != agentOf(t, flagAgent) {
			t.Fatalf("agents %v", got)
		}
	})
	for name, c := range map[string]struct {
		flags []string
		want  string
	}{
		"an unknown phase lists the valid ids": {[]string{"P9=" + flagAgent}, `no phase "P9" in the pack; the phases are P1, P2, P3`},
		"an invalid per-phase spec":            {[]string{"P1=nosuch:model"}, "--agent P1:"},
		"an invalid plain spec":                {[]string{"nosuch:model"}, "nosuch"},
		"a phase named twice":                  {[]string{"P1=" + flagAgent, "P1=" + plain}, "names phase P1 twice"},
	} {
		t.Run(name, func(t *testing.T) {
			r, _, err := start(t, phasesPack, c.flags...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
			if len(by(t, r)) != 0 {
				t.Fatalf("phase runners started: %v", by(t, r))
			}
		})
	}
	t.Run("two plain specs are refused", func(t *testing.T) {
		if _, _, err := phaseAgents(nil, []string{plain, flagAgent}); err == nil || !strings.Contains(err.Error(), "only one plain spec") {
			t.Fatalf("err %v", err)
		}
	})
}

// by returns the phase runners started so far.
func by(t *testing.T, r *runner.Runner) map[string]*task.Task {
	t.Helper()
	m, _ := phaseTasks(t, r)
	return m
}

func TestProjectInitiativeRunRefusesUnrelatedTrackedCard(t *testing.T) {
	r, dir := approvedPhases(t)
	if _, err := runCLI("project", "process", "set", "--project", "demo-app", "files.requests=tickets"); err != nil {
		t.Fatal(err)
	}
	commitFiles(t, dir, map[string]string{"tickets/GCD-41.md": "---\nkey: GCD-99\n---\n# Another ticket\n"})
	gitIn(t, dir, "branch", "-f", "main", "HEAD")
	o := stageRun{Project: "demo-app", Cwd: t.TempDir(), Warn: func(string) {}}
	for _, dryRun := range []bool{true, false} {
		if err := runInitiative(t.Context(), &bytes.Buffer{}, r, o, nil, "ai-agent", "Lan", dryRun); err == nil ||
			!strings.Contains(err.Error(), "tickets/GCD-41.md") || !strings.Contains(err.Error(), "names key") {
			t.Errorf("initiative run (dry run %v) accepted an unrelated tracked file: %v", dryRun, err)
		}
	}
	if by, _ := phaseTasks(t, r); len(by) != 0 {
		t.Error("initiative run recorded a runner for the unsafe card")
	}
}
