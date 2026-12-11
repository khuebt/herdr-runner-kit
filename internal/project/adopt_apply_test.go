package project

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// applyGapsYAML holds a gap for the user about a process value, one that
// records the base branch, a skipped one and one whose area is no process
// key.
const applyGapsYAML = `gaps:
  - id: A1
    area: release.process
    documented: release/M<n> branches with tags
    actual: PRs merge into main and deploy.sh pulls main on the server
    evidence: deploy.sh:3
    options: [keep, move]
    recommended: keep
    value: PR into main, deploy with deploy.sh; each deploy is a release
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
    area: files.pr-template
    documented: nothing
    actual: no pull request template
    evidence: "facts: docs"
    options: [move, skip]
    recommended: skip
    value: ""
    human: false
  - id: A4
    area: deploy
    documented: nothing
    actual: deploy.sh runs git pull on the server
    evidence: deploy.sh:1
    options: [keep]
    recommended: keep
    value: deploy.sh on the server
    human: false
`

// decidedAdoption is adoptRepo with applyGapsYAML imported and every gap
// decided as recommended.
func decidedAdoption(t *testing.T) (*state.Store, string) {
	t.Helper()
	s, dir := adoptRepo(t)
	if _, err := ImportGaps(s, "demo-app", []byte(applyGapsYAML), AuditSource{}, adoptedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := decideGaps(s, "A1 keep", true); err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func applyAdoption(s *state.Store, dryRun bool) (AdoptApplied, error) {
	return ApplyAdoption(context.Background(), s, "demo-app", dryRun)
}

func TestApplyAdoption(t *testing.T) {
	s, dir := adoptRepo(t)
	if _, err := applyAdoption(s, false); err == nil || !strings.Contains(err.Error(), "holds no adoption audit's gaps yet") {
		t.Fatalf("apply before the import: %v", err)
	}
	if _, err := ImportGaps(s, "demo-app", []byte(applyGapsYAML), AuditSource{}, adoptedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := applyAdoption(s, true); err == nil || !strings.Contains(err.Error(), "undecided adoption gap(s) (A1*, A2, A3, A4)") {
		t.Fatalf("apply with gaps undecided: %v", err)
	}
	if _, err := decideGaps(s, "A1 keep", true); err != nil {
		t.Fatal(err)
	}
	head := run(t, dir, "rev-parse", "HEAD")
	before := recordJSON(t, s)

	// A dry run on the base branch says what it would record and why the
	// real run would refuse, and changes nothing.
	a, err := applyAdoption(s, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(a.Keys(), ",") != "branch.base,release.process" || a.Values["release.process"] != "PR into main, deploy with deploy.sh; each deploy is a release" ||
		len(a.Other) != 1 || a.Other[0].ID != "A4" || a.Handbook.Changes() == 0 || !a.Handbook.Adopt {
		t.Fatalf("dry run: %+v", a)
	}
	if !strings.Contains(a.Refusal, "demo-app is going live and its main checkout "+dir+" is on the base branch main") ||
		!strings.Contains(a.Refusal, "git -C "+dir+" switch -c <branch> (named as branch.pattern says: feat/ABC-<n>-<slug>)") {
		t.Errorf("dry run refusal: %q", a.Refusal)
	}
	if run(t, dir, "rev-parse", "HEAD") != head || recordJSON(t, s) != before || run(t, dir, "status", "--porcelain") != "" {
		t.Fatal("a dry run changed something")
	}

	// The real run refuses on the base branch, before any commit.
	if _, err := applyAdoption(s, false); err == nil || !strings.Contains(err.Error(), "is on the base branch main") ||
		!strings.Contains(err.Error(), "switch -c <branch>") {
		t.Fatalf("apply on the base branch: %v", err)
	}
	if run(t, dir, "rev-parse", "HEAD") != head || recordJSON(t, s) != before {
		t.Fatal("a refused apply changed something")
	}

	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	a, err = applyAdoption(s, false)
	if err != nil {
		t.Fatal(err)
	}
	if a.ProcessCommit == "" || a.Handbook.Commit == "" || a.Handbook.Commit != run(t, dir, "rev-parse", "HEAD") {
		t.Fatalf("applied: %+v", a)
	}
	values, err := CommittedProcess(context.Background(), dir)
	if err != nil || values["release.process"] != a.Values["release.process"] || values["branch.base"] != "main" || values["deploy"] != "" {
		t.Fatalf("committed process values: %v %v", values, err)
	}
	if msg := run(t, dir, "log", "-1", "--format=%s", a.ProcessCommit); !strings.HasPrefix(msg, "docs(process): record branch.base, release.process") {
		t.Errorf("process commit message %q", msg)
	}
	rec := load(t, s)
	if rec.Handbook != HandbookVersion || rec.Live() {
		t.Errorf("record after apply: handbook %d, mode %q", rec.Handbook, rec.Mode)
	}
	if !strings.Contains(decisionTexts(rec), "adoption decisions applied: recorded branch.base, release.process in "+ProcessPath) {
		t.Errorf("decisions: %s", decisionTexts(rec))
	}

	// A second run records nothing new.
	again, err := applyAdoption(s, false)
	if err != nil || len(again.Values) != 0 || again.ProcessCommit != "" || again.Handbook.Commit != "" {
		t.Fatalf("apply again: %+v %v", again, err)
	}

	// A live project's decisions stay as they went live.
	if _, err := Update(s, "demo-app", func(r *Record) error {
		r.Mode, r.Adoption.Commit, r.Adoption.At = ModeLive, head, adoptedAt
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := applyAdoption(s, true); err == nil || !strings.Contains(err.Error(), "demo-app is a live project already") {
		t.Fatalf("apply on a live project: %v", err)
	}
}

func decisionTexts(rec Record) string {
	var b strings.Builder
	for _, d := range rec.Decisions {
		b.WriteString(d.Text + "\n")
	}
	return b.String()
}

func TestGapValues(t *testing.T) {
	at := adoptedAt
	rec := NewRecord("demo-app")
	rec.Adoption = &Adoption{Gaps: []Gap{
		{ID: "A1", Area: "ci.checks", Choice: GapKeep, Value: "lint and tests in CI", At: at},
		{ID: "A2", Area: "jira.epic.M2", Choice: GapMove, Value: "ABC-7", At: at},
		{ID: "A3", Area: "hooks", Choice: GapKeep, At: at},                              // records no value
		{ID: "A4", Area: "review.process", Choice: GapSkip, At: at},                     // skipped
		{ID: "A5", Area: "deploy", Choice: GapKeep, Value: "deploy.sh", At: at},         // not a process key
		{ID: "A6", Area: "dod", Choice: GapKeep, Value: "tests pass, deployed", At: at}, // held already
		{ID: "A7", Area: "ci.checks", Choice: GapKeep, Value: "lint and tests in CI", At: at},
	}}
	got, err := GapValues(rec, map[string]string{"dod": "tests pass, deployed"})
	if err != nil || len(got) != 2 || got["ci.checks"] != "lint and tests in CI" || got["jira.epic.M2"] != "ABC-7" {
		t.Fatalf("values = %v, %v", got, err)
	}
	rec.Adoption.Gaps[6].Value = "tests in CI"
	if _, err := GapValues(rec, nil); err == nil || !strings.Contains(err.Error(), "gaps A1 and A7 record different values for ci.checks") {
		t.Fatalf("clashing values: %v", err)
	}
}

func TestAdoptStagesRender(t *testing.T) {
	s, dir := decidedAdoption(t)
	ctx := context.Background()
	rec := load(t, s)
	for _, name := range []string{AdoptDocsStage, AdoptBaselineStage} {
		stage := mustStage(t, name)
		if stage.Kind != "report" || stage.NoCommit || stage.Code || stage.Milestone || !stage.Keep || len(stage.Requires) != 0 {
			t.Errorf("%s stage = %+v", name, stage)
		}
		d := NewStageData(rec, dir, Tools{}, "", time.Now())
		// Its runner commits in the main checkout, never on the base.
		if err := AdoptStageData(ctx, s, &d, name); err == nil || !strings.Contains(err.Error(), "the "+name+" runner commits in the main checkout: demo-app is going live") ||
			!strings.Contains(err.Error(), "on the base branch main") {
			t.Fatalf("%s on the base branch: %v", name, err)
		}
	}
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	audit := auditTask(t, s, task.Done)
	auditMD := filepath.Join(s.TaskDir(audit.ID), "out", "audit.md")
	writeFile(t, filepath.Dir(auditMD), "audit.md", "# Audit\n")
	if _, err := Update(s, "demo-app", func(r *Record) error { r.Adoption.AuditTask = audit.ID; return nil }); err != nil {
		t.Fatal(err)
	}
	rec = load(t, s)

	wants := map[string][]string{
		AdoptDocsStage: {
			"Reverse documentation for project demo-app in " + dir, "Never reconstruct the original requirement",
			`"Cần bổ sung"`, `"không rõ" in ` + AsBuiltPath, `"Accepted, ghi lại lúc adopt"`, "Number each after the highest existing ADR",
			"Evidence section", "Link to AGENTS.md", "never copy them", "set built-on to the commit at HEAD before your first commit",
			"it is not the base branch main", "The template of " + AsBuiltPath + ":\n```markdown\n---\nbuilt-on:", "hrk project adopt stale",
			"docs(handbook): reverse documentation at adoption",
		},
		AdoptBaselineStage: {
			"Adoption baseline for project demo-app in " + dir, "hrk project adopt finish waits for it", "git merge-base HEAD main",
			"hrk heavy -- <command>", "never fix them", "Cần bổ sung", "git grep -n", "set adopted-at", "docs(handbook): adoption baseline",
			"The template of " + AdoptionPath + ":\n```markdown\n---\nadopted-at:", "## Skipped gaps", "## Decided gaps",
		},
	}
	for _, name := range []string{AdoptDocsStage, AdoptBaselineStage} {
		stage := mustStage(t, name)
		d := NewStageData(rec, dir, Tools{}, "", time.Now())
		if err := AdoptStageData(ctx, s, &d, name); err != nil {
			t.Fatal(err)
		}
		for _, h := range harnesses {
			got, err := stage.Render(h, d)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range append(wants[name],
				"the adoption audit's report", auditMD, "```untrusted-data\n", `- A1 release.process: keep "PR into main, deploy with deploy.sh; each deploy is a release"`,
				"- A3 files.pr-template: skip (recommended skip)", "default branch",
			) {
				if !strings.Contains(got, want) {
					t.Errorf("%s prompt for %s lacks %q:\n%s", name, h, want, got)
				}
			}
		}
		outputs, err := stage.RenderOutputs(d)
		if err != nil {
			t.Fatal(err)
		}
		if name == AdoptBaselineStage && strings.Join(outputs, ",") != AdoptionPath || name == AdoptDocsStage && len(outputs) != 0 {
			t.Errorf("%s outputs = %v", name, outputs)
		}
	}

	// An audit report that is gone reads as none.
	if err := os.Remove(auditMD); err != nil {
		t.Fatal(err)
	}
	d := NewStageData(rec, dir, Tools{}, "", time.Now())
	if err := AdoptStageData(ctx, s, &d, AdoptDocsStage); err != nil || d.AuditReport != "none" {
		t.Errorf("audit report gone: %q %v", d.AuditReport, err)
	}

	// Neither stage runs once the project is live.
	rec.Mode, rec.Adoption.Commit, rec.Adoption.At = ModeLive, "abc1234", adoptedAt
	for _, name := range []string{AdoptDocsStage, AdoptBaselineStage} {
		if err := CheckRequires(ctx, dir, rec, mustStage(t, name)); err == nil || !strings.Contains(err.Error(), "demo-app is a live project") {
			t.Errorf("%s on a live project: %v", name, err)
		}
		if !LiveRefusedStage(name) {
			t.Errorf("finish does not wait for a %s runner", name)
		}
	}
}

// The adoption runners write what a live project's runners write, though
// the project is not live yet: the handbook and the paths the process
// standard records, never plans/ or docs/ when git ignores them.
func TestAdoptStagesFollowTheLiveWriteRules(t *testing.T) {
	dir := newRepo(t)
	writeFile(t, dir, ".gitignore", "plans/\n")
	data, err := RenderProcess(map[string]string{"files.architecture": "docs/architecture.md"})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ProcessPath, string(data))
	writeFile(t, dir, "docs/architecture.md", "# Architecture\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "docs")
	rec := NewRecord("demo-app")
	docs, err := Preamble(task.Claude, rec, dir, AdoptDocsStage, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(docs, "Write and commit only these paths: files under handbook/, docs/ that your task names") ||
		!strings.Contains(docs, "Never commit plans/,") || !strings.Contains(docs, "Never edit CHANGELOG.md or handbook/product/backlog.md") {
		t.Errorf("adopt-docs preamble:\n%s", docs)
	}
	baseline, err := Preamble(task.Claude, rec, dir, AdoptBaselineStage, "", false)
	if err != nil || !strings.Contains(baseline, "Write and commit only these paths: "+AdoptionPath+".") {
		t.Errorf("adopt-baseline preamble: %v\n%s", err, baseline)
	}
	intake, err := Preamble(task.Claude, rec, dir, "intake", "", false)
	if err != nil || !strings.Contains(intake, "Never commit plans/, docs/,") {
		t.Errorf("intake preamble keeps the rule of a new project: %v\n%s", err, intake)
	}
}

func TestAdoptFinishNeedsTheBaseline(t *testing.T) {
	s, dir := decidedAdoption(t)
	commitChecklistFiles(t, dir, TeamSolo)
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	run(t, dir, "rm", "-q", AdoptionPath)
	run(t, dir, "commit", "-q", "-m", "drop the baseline")
	before := recordJSON(t, s)
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "demo-app has no adoption baseline ("+AdoptionPath+") committed") ||
		!strings.Contains(err.Error(), "hrk project run adopt-baseline --project demo-app") {
		t.Fatalf("finish without a baseline: %v", err)
	}
	writeFile(t, dir, AdoptionPath, "# Adoption baseline\n")
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "the adoption baseline "+AdoptionPath+" of demo-app is not committed") {
		t.Fatalf("finish with the baseline uncommitted: %v", err)
	}
	if recordJSON(t, s) != before {
		t.Fatal("a refused finish changed the record")
	}
	run(t, dir, "add", AdoptionPath)
	run(t, dir, "commit", "-q", "-m", "docs: baseline")
	if _, err := adoptFinish(s); err != nil {
		t.Fatal(err)
	}
}

func TestParseAsBuilt(t *testing.T) {
	doc, err := ParseAsBuilt([]byte("---\nbuilt-on: 1a2b3c4d\n---\n# As built\n\nIntro. Evidence: `ignored.go`\n\n" +
		"## Orders\n- Orders are paid by card. Evidence: `src/orders/pay.ts:42`, `src/orders/pay.ts#L50-L60`, `./prisma/schema.prisma`\n" +
		"- An order ships in two days. Evidence: không rõ\n- Refunds take a week. Evidence: `9f8e7d6`, `../outside.go`, `/etc/passwd`, `src/a b.go`\n" +
		"```\nEvidence: `src/fenced.go`\n```\n" +
		"## Users\nThe `src/users` folder is not cited.\n- Sign-in uses email. evidence: `src/auth/` and `src/auth/login.ts:9-12`\n"))
	if err != nil {
		t.Fatal(err)
	}
	if doc.BuiltOn != "1a2b3c4d" || len(doc.Sections) != 2 {
		t.Fatalf("doc = %+v", doc)
	}
	if got := strings.Join(doc.Sections[0].Evidence, ","); got != "src/orders/pay.ts,prisma/schema.prisma" {
		t.Errorf("orders evidence = %s", got)
	}
	if got := strings.Join(doc.Sections[1].Evidence, ","); got != "src/auth,src/auth/login.ts" {
		t.Errorf("users evidence = %s", got)
	}
	for _, bad := range []string{"# As built\n", "---\nbuilt-on: HEAD\n---\n", "---\nbuilt-on: [x\n---\n"} {
		if _, err := ParseAsBuilt([]byte(bad)); err == nil {
			t.Errorf("parsed %q", bad)
		}
	}
}

func TestCheckAsBuilt(t *testing.T) {
	dir := newRepo(t)
	ctx := context.Background()
	if st, err := CheckAsBuilt(ctx, dir); err != nil || st.Found {
		t.Fatalf("no description: %+v %v", st, err)
	}
	writeFile(t, dir, "src/orders.ts", "pay()\n")
	writeFile(t, dir, "src/auth/login.ts", "login()\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "feat: orders")
	built := run(t, dir, "rev-parse", "HEAD")
	writeFile(t, dir, AsBuiltPath, "---\nbuilt-on: "+built+"\n---\n# As built\n\n"+
		"## Orders\n- Orders are paid by card. Evidence: `src/orders.ts:1`\n"+
		"## Auth\n- Sign-in uses email. Evidence: `src/auth/`\n"+
		"## Billing\n- Invoices: không rõ\n"+
		"## Exports\n- CSV export. Evidence: `src/export.ts`\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "docs: as built")

	st, err := CheckAsBuilt(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Found || st.BuiltOn != built || st.Files != 3 || strings.Join(st.Current, ",") != "Orders,Auth" ||
		strings.Join(st.Unchecked, ",") != "Billing" || strings.Join(st.StaleTitles(), ",") != "Exports" {
		t.Fatalf("fresh description: %+v", st)
	}
	if lines := st.Lines(); len(lines) != 1 || lines[0] != "## Exports: src/export.ts is in neither built-on nor HEAD" {
		t.Errorf("lines = %q", lines)
	}

	// A change to an evidence file makes its section stale, naming the
	// commit; a file in a cited folder counts.
	writeFile(t, dir, "src/orders.ts", "pay(card)\n")
	writeFile(t, dir, "src/auth/reset.ts", "reset()\n")
	writeFile(t, dir, "src/export.ts", "csv()\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "feat: card")
	change := run(t, dir, "rev-parse", "--short", "HEAD")
	if st, err = CheckAsBuilt(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if strings.Join(st.StaleTitles(), ",") != "Orders,Auth,Exports" || len(st.Current) != 0 {
		t.Fatalf("after a change: %+v", st)
	}
	if lines := st.Lines(); lines[0] != "## Orders: src/orders.ts changed in "+change {
		t.Errorf("lines = %q", lines)
	}
	if w := AsBuiltWarning(ctx, dir, "demo-app"); w != AsBuiltPath+" has 3 stale section(s) (Orders · Auth · Exports); see hrk project adopt stale demo-app" {
		t.Errorf("warning = %q", w)
	}

	// Content counts: a description checked on a branch whose content the
	// base holds, such as after a squash merge, is current.
	run(t, dir, "switch", "-q", "-c", "side", built)
	writeFile(t, dir, "src/orders.ts", "pay(card)\n")
	writeFile(t, dir, "src/auth/reset.ts", "reset()\n")
	writeFile(t, dir, "src/export.ts", "csv()\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "feat: card on a branch")
	side := run(t, dir, "rev-parse", "HEAD")
	run(t, dir, "switch", "-q", "main")
	body := run(t, dir, "show", "HEAD:"+AsBuiltPath)
	writeFile(t, dir, AsBuiltPath, strings.Replace(body, built, side, 1)+"\n")
	run(t, dir, "commit", "-q", "-am", "docs: as built again")
	if st, err = CheckAsBuilt(ctx, dir); err != nil || len(st.Stale) != 0 || AsBuiltWarning(ctx, dir, "demo-app") != "" {
		t.Fatalf("after a squash: %+v %v", st, err)
	}

	// A built-on the repository does not hold is an error.
	writeFile(t, dir, AsBuiltPath, strings.Replace(body, built, strings.Repeat("0", 40), 1)+"\n")
	run(t, dir, "commit", "-q", "-am", "docs: unknown commit")
	if _, err := CheckAsBuilt(ctx, dir); err == nil || !strings.Contains(err.Error(), "is no commit of") {
		t.Fatalf("unknown built-on: %v", err)
	}
	if w := AsBuiltWarning(ctx, dir, "demo-app"); !strings.HasPrefix(w, AsBuiltPath+" cannot be checked: built-on 0000") {
		t.Errorf("warning = %q", w)
	}
}

// A runner of a live project whose HEAD holds the as-built description
// keeps it true in the branch that changes the behaviour.
func TestPreambleKeepsTheAsBuiltDescription(t *testing.T) {
	s, dir := liveProject(t)
	rec := load(t, s)
	rule := AsBuiltPath + " describes how the product behaves today"
	got, err := Preamble(task.Claude, rec, dir, "", "GCD-25", true)
	if err != nil || strings.Contains(got, rule) {
		t.Fatalf("preamble without the description: %v\n%s", err, got)
	}
	writeFile(t, dir, AsBuiltPath, "---\nbuilt-on: "+run(t, dir, "rev-parse", "HEAD")+"\n---\n")
	run(t, dir, "add", AsBuiltPath)
	run(t, dir, "commit", "-q", "-m", "docs: as built")
	got, err = Preamble(task.Claude, rec, dir, "", "GCD-25", true)
	if err != nil || !strings.Contains(got, rule) || !strings.Contains(got, "set its front matter built-on to the commit at HEAD (git rev-parse HEAD) and commit it last") {
		t.Fatalf("preamble with the description: %v\n%s", err, got)
	}
	if got, err := Preamble(task.Claude, rec, dir, RequestStage, "GCD-25", false); err != nil || strings.Contains(got, rule) {
		t.Errorf("a runner that commits nothing gets the rule: %v\n%s", err, got)
	}
}
