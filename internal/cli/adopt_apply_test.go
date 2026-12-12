package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/project"
)

// adoptGaps holds a gap for the user about a process value, one that
// records the base branch and one whose area is no process key.
const adoptGaps = `gaps:
  - id: A1
    area: release.process
    documented: release/M<n> branches
    actual: PRs merge into main and deploy.sh pulls main
    evidence: deploy.sh:3
    options: [keep, move]
    recommended: keep
    value: PR into main, deploy with deploy.sh
    human: true
  - id: A2
    area: branch.base
    documented: nothing
    actual: PRs target main
    evidence: "facts: origin/HEAD -> origin/main"
    options: [keep, skip]
    recommended: keep
    value: main
    human: false
  - id: A3
    area: deploy
    documented: nothing
    actual: deploy.sh runs git pull on the server
    evidence: deploy.sh:1
    options: [keep]
    recommended: keep
    value: deploy.sh on the server
    human: false
  - id: A4
    area: files.requests
    documented: handbook/requests
    actual: Request cards go in handbook/requests
    evidence: handbook/README.md
    options: [keep, skip]
    recommended: keep
    value: handbook/requests
    human: false
`

func TestProjectAdoptApplyAndStages(t *testing.T) {
	r, dir := adoptRunner(t)
	t.Setenv("HRK_TASK", "")
	gitIn(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitIn(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	if _, err := runCLI("project", "register", dir, "--name", "demo-app", "--team", "solo"); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI(append([]string{"project", "process", "set", "--project", "demo-app"}, processArgs(project.TeamSolo, "branch.base", "release.process")...)...); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI("project", "adopt", "apply", "demo-app"); err == nil || !strings.Contains(err.Error(), "holds no adoption audit's gaps yet") {
		t.Fatalf("apply before the audit: %v", err)
	}
	gaps := filepath.Join(t.TempDir(), project.GapsFile)
	if err := os.WriteFile(gaps, []byte(adoptGaps), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI("project", "adopt", "decide", "demo-app", "--import-gaps", gaps); err != nil {
		t.Fatal(err)
	}
	// The stages wait for every gap to be decided.
	if _, err := runStage(t.Context(), r, stageRun{Project: "demo-app", Stage: project.AdoptDocsStage, Cwd: dir}); err == nil ||
		!strings.Contains(err.Error(), "undecided adoption gap(s)") {
		t.Fatalf("docs runner with gaps undecided: %v", err)
	}
	if _, err := runIn("A1 keep\n", "project", "adopt", "decide", "demo-app", "--stdin", "--accept-recommended"); err != nil {
		t.Fatal(err)
	}
	// A value set after the decision is replaced, and apply says so.
	// During an adoption process set refuses the base branch, and records
	// branch.base before anything else; here it lands through a merge.
	gitIn(t, dir, "switch", "-q", "-c", "chore/process")
	if _, err := runCLI("project", "process", "set", "--project", "demo-app", "release.process=human set value"); err == nil ||
		!strings.Contains(err.Error(), "does not guess it during an adoption") {
		t.Fatalf("process set without branch.base during the adoption: %v", err)
	}
	if _, err := runCLI("project", "process", "set", "--project", "demo-app", "release.process=human set value", "branch.base=main"); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "switch", "-q", "main")
	gitIn(t, dir, "merge", "-q", "--ff-only", "chore/process")
	head := gitIn(t, dir, "rev-parse", "HEAD")

	out, err := runCLI("project", "adopt", "apply", "demo-app", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"would record release.process: human set value -> PR into main, deploy with deploy.sh\n",
		"note: A3 deploy is not a process key; the baseline lists it\n", "add    handbook/foundation/architecture.md\n",
		"would record files.requests=handbook/requests",
		"dry run: would record 2 value(s) and change ", "note: apply would refuse now: demo-app is going live and its main checkout " + dir + " is on the base branch main",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %q:\n%s", want, out)
		}
	}
	if gitIn(t, dir, "rev-parse", "HEAD") != head {
		t.Fatal("a dry run committed")
	}
	if out, err := runCLI("project", "adopt", "apply", "demo-app"); err == nil || !strings.Contains(err.Error(), "on the base branch main") ||
		!strings.Contains(err.Error(), "-c ") || strings.Contains(out, "recorded") || strings.Contains(out, "note:") {
		t.Fatalf("apply on the base branch: %q %v", out, err)
	}
	if out, err := runCLI("project", "status", "demo-app"); err != nil || !strings.Contains(out, "next: apply the decided values of files.requests, release.process and the handbook layout") {
		t.Fatalf("status before apply: %q %v", out, err)
	}

	// Each stage's runner commits in the main checkout, never on the base.
	if _, err := runStage(t.Context(), r, stageRun{Project: "demo-app", Stage: project.AdoptBaselineStage, Cwd: dir}); err == nil ||
		!strings.Contains(err.Error(), "the adopt-baseline runner commits in the main checkout") {
		t.Fatalf("baseline runner on the base branch: %v", err)
	}

	gitIn(t, dir, "switch", "-q", "-c", "chore/adopt")
	out, err = runCLI("project", "adopt", "apply", "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"recorded release.process: human set value -> PR into main, deploy with deploy.sh\n",
		"committed 2 value(s) in handbook/foundation/process.md: ",
		"handbook file(s); committed in ", "process of demo-app: ",
		"next: write the reverse docs, then the baseline, on this branch: hrk project run adopt-docs --project demo-app, then hrk project run adopt-baseline --project demo-app\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("apply lacks %q:\n%s", want, out)
		}
	}
	if got := gitIn(t, dir, "show", "HEAD:"+project.ProcessPath); !strings.Contains(got, "files.requests: handbook/requests") {
		t.Errorf("adopt apply did not commit the request folder")
	}
	if strings.Contains(out, "files.requests names handbook/requests, which HEAD does not hold") {
		t.Errorf("adopt apply warned about an unused request folder: %q", out)
	}
	if out, err := runCLI("project", "adopt", "apply", "demo-app"); err != nil || !strings.Contains(out, "nothing to apply") {
		t.Fatalf("apply again: %q %v", out, err)
	}
	if out, err := runCLI("project", "status", "demo-app"); err != nil || !strings.Contains(out, "next: write the reverse docs, then the adoption baseline") ||
		!strings.Contains(out, "adoption baseline: handbook/product/adoption.md not committed\n") {
		t.Fatalf("status after apply: %q %v", out, err)
	}

	var notes []string
	warn := func(line string) { notes = append(notes, line) }
	docs, err := runStage(t.Context(), r, stageRun{Project: "demo-app", Stage: project.AdoptDocsStage, Cwd: dir, Warn: warn})
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := runStage(t.Context(), r, stageRun{Project: "demo-app", Stage: project.AdoptBaselineStage, Cwd: dir, Warn: warn})
	if err != nil {
		t.Fatal(err)
	}
	if docs.Kind != "report" || docs.UseWorktree || docs.Cwd != dir || !docs.Keep || !strings.Contains(docs.Prompt, `"Accepted, ghi lại lúc adopt"`) {
		t.Errorf("docs task = %+v", docs)
	}
	if !slices.Contains(baseline.After, docs.ID) || !strings.Contains(baseline.Prompt, "the merge base of HEAD with origin/main") {
		t.Errorf("baseline task: after %v\n%s", baseline.After, baseline.Prompt)
	}
	if !slices.ContainsFunc(notes, func(n string) bool { return strings.Contains(n, "adopt-baseline waits for "+docs.ID) }) {
		t.Errorf("notes = %q", notes)
	}
}

func TestProjectAdoptStale(t *testing.T) {
	_, dir := adoptRunner(t)
	t.Setenv("HRK_TASK", "")
	if _, err := runCLI("project", "register", dir, "--name", "demo-app", "--team", "solo"); err != nil {
		t.Fatal(err)
	}
	if out, err := runCLI("project", "adopt", "stale", "demo-app"); err != nil || !strings.HasSuffix(out, "demo-app holds no "+project.AsBuiltPath+" at HEAD; nothing to check\n") ||
		!strings.Contains(out, "has no remote to fetch, so the kit reads the local branch main as it is") {
		t.Fatalf("stale without a description: %q %v", out, err)
	}
	commitFiles(t, dir, map[string]string{"src/orders.ts": "pay()\n"})
	built := gitIn(t, dir, "rev-parse", "HEAD")
	commitFiles(t, dir, map[string]string{project.AsBuiltPath: "---\nbuilt-on: " + built + "\n---\n# As built\n\n" +
		"## Orders\n- Paid by card. Evidence: `src/orders.ts:1`\n## Billing\n- Invoices: không rõ\n"})
	out, err := runCLI("project", "adopt", "stale", "demo-app")
	since := gitIn(t, dir, "rev-parse", "HEAD")
	if err != nil || !strings.HasSuffix(out, "\nbase: main at "+since[:12]+" (no remote: the local branch as it is)\n"+project.AsBuiltPath+" of demo-app: built on "+built[:12]+", last changed in "+since[:12]+", 1 evidence file(s); 0 stale, 1 current, 1 without evidence\nwithout evidence: Billing\n") {
		t.Fatalf("stale on a fresh description: %q %v", out, err)
	}
	commitFiles(t, dir, map[string]string{"src/orders.ts": "pay(card)\n"})
	change := gitIn(t, dir, "rev-parse", "--short", "HEAD")
	out, err = runCLI("project", "adopt", "stale", "demo-app")
	if err == nil || err.Error() != "1 section(s) of "+project.AsBuiltPath+" are stale" ||
		!strings.Contains(out, "stale ## Orders: src/orders.ts changed in "+change+"\n") ||
		!strings.Contains(out, "next: the changes came from pull requests merged already, so take a request to refresh the description") {
		t.Fatalf("stale after a change: %q %v", out, err)
	}
	// A change on a branch still open goes into its own pull request.
	gitIn(t, dir, "switch", "-q", "-c", "feat/cash")
	commitFiles(t, dir, map[string]string{"src/orders.ts": "pay(cash)\n"})
	if out, err := runCLI("project", "adopt", "stale", "demo-app"); err == nil || !strings.Contains(out, "next: update the stale sections and their evidence in the pull request that changed them") {
		t.Fatalf("stale on an open branch: %q %v", out, err)
	}
	gitIn(t, dir, "switch", "-q", "main")

	// Missing evidence and a built-on that is no commit are reported, and
	// neither makes the description stale.
	zero := strings.Repeat("0", 40)
	commitFiles(t, dir, map[string]string{project.AsBuiltPath: "---\nbuilt-on: " + zero + "\n---\n# As built\n\n" +
		"## Orders\n- Paid by card. Evidence: `src/orders.ts:1`\n## Exports\n- CSV. Evidence: `src/export.ts`\n- PDF. Evidence: `pnpm export:pdf`\n"})
	out, err = runCLI("project", "adopt", "stale", "demo-app")
	if err != nil || !strings.Contains(out, "warning: built-on "+zero+" of "+project.AsBuiltPath+" is no commit of this repository") ||
		!strings.Contains(out, "missing evidence ## Exports: src/export.ts\n") || strings.Contains(out, "stale ##") ||
		!strings.Contains(out, "unread evidence ## Exports: line 10: `pnpm export:pdf` is no path in the repository\n") {
		t.Fatalf("stale with missing evidence: %q %v", out, err)
	}
}

// A live project runs neither adoption stage: its docs and baseline come
// before it goes live.
func TestProjectRunAdoptStagesRefusedOnALiveProject(t *testing.T) {
	r, dir := liveRunner(t)
	for _, stage := range []string{project.AdoptDocsStage, project.AdoptBaselineStage} {
		if _, err := runStage(t.Context(), r, stageRun{Project: "demo-app", Stage: stage, Cwd: dir}); err == nil || !strings.Contains(err.Error(), "live project") {
			t.Errorf("%s on a live project: %v", stage, err)
		}
	}
}

// apply says a layout file is kept in place of the standard one only when
// handbook apply really kept it, and names the backlog items it superseded.
func TestPrintAdoptAppliedEquivalents(t *testing.T) {
	risks := project.HandbookDoc{Path: "handbook/product/risks.md"}
	a := project.AdoptApplied{
		Other: []project.Gap{
			{ID: "A5", Area: "handbook/product/risks.md", Choice: project.GapKeep, Value: "docs/risks.md"},
			{ID: "A6", Area: project.CharterPath, Choice: project.GapKeep, Value: "the charter lives in Notion"},
		},
		Handbook: project.HandbookApply{Steps: []project.HandbookStep{
			{Doc: risks, Path: "docs/risks.md", Action: project.HandbookKeep},
			{Doc: project.HandbookDoc{Path: project.CharterPath}, Path: project.CharterPath, Action: project.HandbookAdd},
		}},
		Superseded: []string{"B2"},
	}
	var out strings.Builder
	printAdoptApplied(&out, "demo-app", a, true, true)
	for _, want := range []string{
		"note: A5 keeps docs/risks.md in place of handbook/product/risks.md; the handbook gets no duplicate of it\n",
		"note: A6 names the charter lives in Notion in place of " + project.CharterPath + ", but that is no file of the repository, so the handbook keeps or adds " + project.CharterPath + "\n",
		"backlog B2: would be superseded, as its gap is no longer decided so\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}
