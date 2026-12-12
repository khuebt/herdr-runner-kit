package project

import (
	"context"
	"fmt"
	"os"
	"os/exec"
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
	return ApplyAdoption(context.Background(), s, "demo-app", dryRun, false)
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
		!strings.Contains(a.Refusal, "git -C "+dir+" switch --no-track -c 'feat/ABC-<ticket number>-adopt-delivery-process' origin/main (as branch.pattern names branches, with the ticket of this work)") {
		t.Errorf("dry run refusal: %q", a.Refusal)
	}
	if run(t, dir, "rev-parse", "HEAD") != head || recordJSON(t, s) != before || run(t, dir, "status", "--porcelain") != "" {
		t.Fatal("a dry run changed something")
	}

	// The real run refuses on the base branch, before any commit.
	if _, err := applyAdoption(s, false); err == nil || !strings.Contains(err.Error(), "is on the base branch main") ||
		!strings.Contains(err.Error(), "-c ") {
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
	if !strings.Contains(decisionTexts(rec), "adoption decisions applied (base origin/main at "+run(t, dir, "rev-parse", "--short=12", "origin/main")+"): recorded branch.base, release.process in "+ProcessPath) {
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
		// Before branch.base is recorded, the kit does not guess it.
		if err := AdoptStageData(ctx, s, &d, name, false); err == nil || !strings.Contains(err.Error(), "the "+name+" runner commits in the main checkout: demo-app is going live") ||
			!strings.Contains(err.Error(), "does not guess it during an adoption") {
			t.Fatalf("%s before branch.base: %v", name, err)
		}
	}
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{baseBranchKey: "main"}); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "switch", "-q", "main")
	run(t, dir, "merge", "-q", "--ff-only", "chore/adopt")
	for _, name := range []string{AdoptDocsStage, AdoptBaselineStage} {
		d := NewStageData(rec, dir, Tools{}, "", time.Now())
		if err := AdoptStageData(ctx, s, &d, name, false); err == nil || !strings.Contains(err.Error(), "on the base branch main") {
			t.Fatalf("%s on the base branch: %v", name, err)
		}
	}
	run(t, dir, "switch", "-q", "chore/adopt")
	audit := auditTask(t, s, task.Done)
	auditMD := filepath.Join(s.TaskDir(audit.ID), "out", "audit.md")
	writeFile(t, filepath.Dir(auditMD), "audit.md", "# Audit\n")
	if _, err := Update(s, "demo-app", func(r *Record) error { r.Adoption.AuditTask = audit.ID; return nil }); err != nil {
		t.Fatal(err)
	}
	rec = load(t, s)

	mb := run(t, dir, "merge-base", "HEAD", "origin/main")
	wants := map[string][]string{
		AdoptDocsStage: {
			"Reverse documentation for project demo-app in " + dir, "Never reconstruct the original requirement",
			`"Cần bổ sung"`, `"không rõ" in ` + AsBuiltPath, `"Accepted, ghi lại lúc adopt"`, "Number each after the highest existing ADR",
			"Evidence section", "Link to AGENTS.md", "never copy them", "set built-on to " + mb + ", the merge base of HEAD with origin/main", "this branch builds on " + mb,
			"it is not the base branch main", "The template of " + AsBuiltPath + ":\n```markdown\n---\nbuilt-on:", "### groups of short bullets",
			"| Limit or issue | Impact | Evidence |", "  Evidence: `src/orders/service.ts:42`", "language the repository's docs are written in",
			"docs(handbook): reverse documentation at adoption",
		},
		AdoptBaselineStage: {
			"Adoption baseline for project demo-app in " + dir, "the adoption does not finish without it", "Adopt commit: " + mb + ", the merge base of HEAD with origin/main", `"Cần bổ sung" places in handbook/ at `, "set adopted-at in its front matter to " + mb,
			"the repository's own command, such as pnpm lint, never with a wrapper", "never fix them", "Cần bổ sung", "git grep -n", "set adopted-at", "docs(handbook): adoption baseline",
			"The template of " + AdoptionPath + ":\n```markdown\n---\nadopted-at:", "## Skipped gaps", "## Decided gaps",
		},
	}
	for _, name := range []string{AdoptDocsStage, AdoptBaselineStage} {
		stage := mustStage(t, name)
		d := NewStageData(rec, dir, Tools{}, "", time.Now())
		if err := AdoptStageData(ctx, s, &d, name, false); err != nil {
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
	if err := AdoptStageData(ctx, s, &d, AdoptDocsStage, false); err != nil || d.AuditReport != "none" {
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
		!strings.Contains(docs, "Never commit "+(RequestLayout{}).originalDir()+"/, plans/,") ||
		!strings.Contains(docs, "Never edit CHANGELOG.md or handbook/product/backlog.md") {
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
	writeFile(t, dir, AdoptionPath, baselineDoc(t, dir))
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "the adoption baseline "+AdoptionPath+" of demo-app is not committed") {
		t.Fatalf("finish with the baseline uncommitted: %v", err)
	}
	if recordJSON(t, s) != before {
		t.Fatal("a refused finish changed the record")
	}
	run(t, dir, "add", AdoptionPath)
	commitAt(t, dir, "docs: baseline", adoptedAt.Add(time.Minute))
	if _, err := adoptFinish(s); err != nil {
		t.Fatal(err)
	}
}

// adopt finish refuses a committed baseline that is not this adoption's:
// the template as it is, no adopted-at, an adopted-at that is no commit of
// HEAD's history, or one committed before a gap was last decided.
func TestAdoptFinishRefusesABaselineNotOfThisAdoption(t *testing.T) {
	tmpl, err := adoptionTemplate(AdoptionPath)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, want string
		doc        func(t *testing.T, dir string) string
		at         time.Time
	}{
		{"template", "still holds a <commit …> placeholder of its template", func(*testing.T, string) string { return tmpl + "\n" }, adoptedAt.Add(time.Minute)},
		{"no adopted-at", "has no adopted-at commit in its front matter", func(*testing.T, string) string { return "# Adoption baseline\n" }, adoptedAt.Add(time.Minute)},
		{
			"not a commit", "adopted-at " + strings.Repeat("0", 40) + " of the adoption baseline " + AdoptionPath + " of demo-app is no commit of",
			func(*testing.T, string) string {
				return "---\nadopted-at: " + strings.Repeat("0", 40) + "\n---\n# Adoption baseline\n"
			}, adoptedAt.Add(time.Minute),
		},
		{"not an ancestor", "of demo-app is not in the history of HEAD", func(t *testing.T, dir string) string {
			run(t, dir, "switch", "-q", "-c", "side")
			run(t, dir, "commit", "-q", "--allow-empty", "-m", "side")
			doc := "---\nadopted-at: " + run(t, dir, "rev-parse", "HEAD") + "\n---\n# Adoption baseline\n"
			run(t, dir, "switch", "-q", "chore/adopt")
			return doc
		}, adoptedAt.Add(time.Minute)},
		{
			"before the decisions", "was committed on " + adoptedAt.Add(-time.Hour).Local().Format(time.DateTime) + ", before a gap was last decided on " + adoptedAt.Local().Format(time.DateTime),
			func(t *testing.T, dir string) string { return baselineDoc(t, dir) + "\nrewritten\n" }, adoptedAt.Add(-time.Hour),
		},
		{"not the merge base", "the merge base of HEAD and origin/main, so the baseline describes another commit", func(t *testing.T, dir string) string {
			return "---\nadopted-at: " + run(t, dir, "rev-parse", "HEAD") + "\n---\n# Adoption baseline\n"
		}, adoptedAt.Add(time.Minute)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, dir := decidedAdoption(t)
			commitChecklistFiles(t, dir, TeamSolo)
			run(t, dir, "switch", "-q", "-c", "chore/adopt")
			writeFile(t, dir, AdoptionPath, c.doc(t, dir))
			run(t, dir, "add", AdoptionPath)
			commitAt(t, dir, "docs: baseline", c.at)
			before := recordJSON(t, s)
			if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), c.want) ||
				!strings.Contains(err.Error(), "write it again on this branch: hrk project run adopt-baseline --project demo-app") {
				t.Fatalf("finish: %v", err)
			}
			if recordJSON(t, s) != before {
				t.Fatal("a refused finish changed the record")
			}
		})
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
	if got := strings.Join(doc.Sections[0].Evidence, ","); got != "src/orders/pay.ts,prisma/schema.prisma,src/a b.go" {
		t.Errorf("orders evidence = %s", got)
	}
	if got := strings.Join(doc.Sections[1].Evidence, ","); got != "src/auth,src/auth/login.ts" {
		t.Errorf("users evidence = %s", got)
	}
	// The repository root and the .git folder name no tracked file.
	doc, err = ParseAsBuilt([]byte("---\nbuilt-on: 1a2b3c4d\n---\n## Repo\n- Evidence: `.`, `./`, `.git`, `.git/config`, `.GIT/hooks/pre-commit`, `.github/workflows/ci.yml`, `.gitignore`\n"))
	if err != nil || strings.Join(doc.Sections[0].Evidence, ",") != ".github/workflows/ci.yml,.gitignore" {
		t.Errorf("repo evidence = %+v %v", doc, err)
	}
	for _, bad := range []string{"# As built\n", "---\nbuilt-on: HEAD\n---\n", "---\nbuilt-on: [x\n---\n"} {
		if _, err := ParseAsBuilt([]byte(bad)); err == nil {
			t.Errorf("parsed %q", bad)
		}
	}
}

// evidenceForms are the ways a statement cites a file, each with the
// file it names, "" when it names none.
var evidenceForms = []struct{ span, want string }{
	{"packages/db/prisma/schema.prisma:52,238,466,778", "packages/db/prisma/schema.prisma"},
	{"packages/shared/src/channels.ts:87-90,103-106", "packages/shared/src/channels.ts"},
	{"src/a.ts:13", "src/a.ts"},
	{"src/a.ts:10-20", "src/a.ts"},
	{"src/a.ts:10-20,30-40", "src/a.ts"},
	{"src/a.ts:10-20, 30-40", "src/a.ts"},
	{"src/a.ts:10:5", "src/a.ts"},
	{"src/a.ts:L10-L20", "src/a.ts"},
	{"src/a.ts#L10", "src/a.ts"},
	{"src/a.ts#L10-L20", "src/a.ts"},
	{"src/a.ts#L10C5-L12C3", "src/a.ts"},
	{"src/v2/file10.ts", "src/v2/file10.ts"},
	{"config/app:prod.yaml", "config/app:prod.yaml"},
	{"docs/user guide/setup.md:4", "docs/user guide/setup.md"},
	{"src/odd`name.ts:3", "src/odd`name.ts"},
	{"src/a.ts:10–20", "src/a.ts"},
	{"src/a.ts:10–20,30–40", "src/a.ts"},
	{"src/a.ts (line 10)", "src/a.ts"},
	{"src/a.ts (lines 10-20)", "src/a.ts"},
	{"src/a.ts L10", "src/a.ts"},
	{"src/a.ts lines 10-20", "src/a.ts"},
	{"pnpm lint", ""},
	{"git log -- src/x", ""},
	{"node scripts/build.js", ""},
	{"go test ./internal/...", ""},
	{"bash scripts/x.sh", ""},
	{"scripts/run.sh --fast", ""},
	{"9f8e7d6", ""},
}

// evidenceSpan cites span as markdown does: one backtick, or two when it
// holds one.
func evidenceSpan(span string) string {
	if strings.Contains(span, "`") {
		return "`` " + span + " ``"
	}
	return "`" + span + "`"
}

func TestEvidenceFormsInBulletsAndTables(t *testing.T) {
	for _, c := range evidenceForms {
		bullet := "---\nbuilt-on: 1a2b3c4d\n---\n# As built\n\n| Area | Today |\n|---|---|\n| Orders | `summary.ts` |\n\n" +
			"## Features\n\n### Orders\n\n- Orders are paid by card.\n  Evidence: " + evidenceSpan(c.span) + "\n"
		table := "---\nbuilt-on: 1a2b3c4d\n---\n## Limits and known issues\n\n| Limit or issue | Impact | Evidence |\n|---|---|---|\n" +
			"| Exports stop at 10 000 rows \\| no paging | admins | " + evidenceSpan(c.span) + " |\n\nAfter the table: `not/cited.ts`\n"
		for layout, text := range map[string]string{"bullet": bullet, "table": table} {
			doc, err := ParseAsBuilt([]byte(text))
			if err != nil || len(doc.Sections) != 1 {
				t.Fatalf("%s %q: %+v %v", layout, c.span, doc, err)
			}
			if got := strings.Join(doc.Sections[0].Evidence, ","); got != c.want {
				t.Errorf("%s %q: evidence = %q, want %q", layout, c.span, got, c.want)
			}
		}
	}
}

// Evidence under a translated or annotated word is read; what looks like
// evidence but names no path is listed with its line and why.
func TestParseAsBuiltReadsEvidenceWordsAndListsWhatItCannot(t *testing.T) {
	doc, err := ParseAsBuilt([]byte("---\nbuilt-on: 1a2b3c4d\n---\n# As built\n\n" +
		"## Tính năng\n\n- Đơn hàng trả bằng thẻ.\n  Bằng chứng: `src/orders/pay.ts:42`\n" +
		"- Refunds.\n  Evidence (path): `src/orders/refund.ts`\n" +
		"- Exports.\n  Evidence: src/export.ts\n" +
		"- Search.\n  Evidence `src/search.ts`\n" +
		"- Lint.\n  Evidence: `pnpm lint`, `9f8e7d6`\n" +
		"- Billing.\n  Evidence: không rõ\n\n" +
		"## Giới hạn\n\n| Giới hạn | Bằng chứng |\n|---|---|\n| Mười kênh | `src/channels.ts#L3` |\n| Chậm | không rõ |\n\n" +
		"| Limit | Evidence (path) |\n|---|---|\n| Rows | `src/rows.ts` |\n| Paging | see the code |\n"))
	if err != nil || len(doc.Sections) != 2 {
		t.Fatalf("doc = %+v %v", doc, err)
	}
	if got := strings.Join(doc.Sections[0].Evidence, ","); got != "src/orders/pay.ts,src/orders/refund.ts" {
		t.Errorf("features evidence = %s", got)
	}
	want := "line 13: evidence with no path in backticks|line 15: evidence with no colon after it, as Evidence: `path`|line 17: `pnpm lint` is no path in the repository"
	if got := strings.Join(doc.Sections[0].Unread, "|"); got != want {
		t.Errorf("features unread = %q, want %q", got, want)
	}
	if got := strings.Join(doc.Sections[1].Evidence, ","); got != "src/channels.ts,src/rows.ts" {
		t.Errorf("limits evidence = %s", got)
	}
	if got := strings.Join(doc.Sections[1].Unread, "|"); got != "line 31: evidence with no path in backticks" {
		t.Errorf("limits unread = %q", got)
	}
}

func TestParseAsBuiltReadsBothLayouts(t *testing.T) {
	doc, err := ParseAsBuilt([]byte("---\nbuilt-on: 1a2b3c4d\n---\n# As built\n\nCách sản phẩm chạy hôm nay.\n\n" +
		"| Area | Today |\n|---|---|\n| Features | Orders and refunds |\n\n" +
		"## Features\n\n### Orders\n\n- Orders are paid by card.\n  Evidence: `src/orders/pay.ts:42`, `prisma/schema.prisma:52,238`\n" +
		"- Old layout line. Evidence: `src/orders/refund.ts`\n\n" +
		"## Limits and known issues\n\n| Limit or issue | Impact | Evidence |\n|---|---|---|\n" +
		"| Exports stop at 10 000 rows | admins | `src/export.ts:12-20`, `src/export/limits.ts` |\n| Slow search | users | không rõ |\n" +
		"| Old cell | users | Evidence: `src/search.ts` |\n"))
	if err != nil || len(doc.Sections) != 2 {
		t.Fatalf("doc = %+v %v", doc, err)
	}
	if got := strings.Join(doc.Sections[0].Evidence, ","); got != "src/orders/pay.ts,prisma/schema.prisma,src/orders/refund.ts" {
		t.Errorf("features evidence = %s", got)
	}
	if got := strings.Join(doc.Sections[1].Evidence, ","); got != "src/export.ts,src/export/limits.ts,src/search.ts" {
		t.Errorf("limits evidence = %s", got)
	}
}

// The as-built template, filled in, is read the same as written: each
// section's evidence, none of it missing.
func TestCheckAsBuiltOfTheTemplateLayout(t *testing.T) {
	dir := newRepo(t)
	ctx := context.Background()
	writeFile(t, dir, "packages/db/prisma/schema.prisma", "model Order {}\n")
	writeFile(t, dir, "packages/shared/src/channels.ts", "export const channels = []\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "feat: orders")
	base := run(t, dir, "rev-parse", "HEAD")
	writeFile(t, dir, AsBuiltPath, "---\nbuilt-on: "+base+"\n---\n# As built\n\n## Data\n\n### Orders\n\n- An order belongs to one channel.\n"+
		"  Evidence: `packages/db/prisma/schema.prisma:52,238,466,778`, `packages/shared/src/channels.ts:87-90,103-106`\n\n"+
		"## Limits and known issues\n\n| Limit or issue | Impact | Evidence |\n|---|---|---|\n| Ten channels at most | admins | `packages/shared/src/channels.ts#L3` |\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "docs: as built")
	st, err := CheckAsBuilt(ctx, dir)
	if err != nil || len(st.Missing) != 0 || strings.Join(st.Current, ",") != "Data,Limits and known issues" || st.Files != 2 {
		t.Fatalf("filled template: %+v %v", st, err)
	}
	writeFile(t, dir, "packages/shared/src/channels.ts", "export const channels = [\"chat\"]\n")
	run(t, dir, "commit", "-q", "-am", "feat: chat channel")
	if st, err = CheckAsBuilt(ctx, dir); err != nil || strings.Join(st.StaleTitles(), ",") != "Data,Limits and known issues" {
		t.Fatalf("after a change: %+v %v", st, err)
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
	base := run(t, dir, "rev-parse", "HEAD")
	describe := func(builtOn string) string {
		return "---\nbuilt-on: " + builtOn + "\n---\n# As built\n\n" +
			"## Orders\n- Orders are paid by card. Evidence: `src/orders.ts:1`\n" +
			"## Auth\n- Sign-in uses email. Evidence: `src/auth/`\n" +
			"## Billing\n- Invoices: không rõ\n" +
			"## Exports\n- CSV export. Evidence: `src/export.ts`\n" +
			"## Keys\n- Secrets come from the environment. Evidence: `ENCRYPTION_KEY`, `src/orders.ts`\n"
	}
	writeFile(t, dir, AsBuiltPath, describe(base))
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "docs: as built")
	described := run(t, dir, "rev-parse", "HEAD")

	// A cited file the repository does not hold is missing evidence, not
	// a stale section, and no warning.
	st, err := CheckAsBuilt(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Found || st.BuiltOn != base || st.Since != described || st.Warning != "" || st.Files != 4 ||
		strings.Join(st.Current, ",") != "Orders,Auth,Keys" || strings.Join(st.Unchecked, ",") != "Billing" || len(st.Stale) != 0 {
		t.Fatalf("fresh description: %+v", st)
	}
	if lines := st.MissingLines(); strings.Join(lines, "|") != "## Exports: src/export.ts|## Keys: ENCRYPTION_KEY" {
		t.Errorf("missing lines = %q", lines)
	}
	if w := AsBuiltWarning(ctx, dir, "demo-app"); w != "" {
		t.Errorf("warning on missing evidence = %q", w)
	}

	// A change to an evidence file makes its section stale, naming the
	// commit; a file in a cited folder counts, and so does a cited file
	// that appears.
	writeFile(t, dir, "src/orders.ts", "pay(card)\n")
	writeFile(t, dir, "src/auth/reset.ts", "reset()\n")
	writeFile(t, dir, "src/export.ts", "csv()\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "feat: card")
	change := run(t, dir, "rev-parse", "--short", "HEAD")
	if st, err = CheckAsBuilt(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if strings.Join(st.StaleTitles(), ",") != "Orders,Auth,Exports,Keys" || len(st.Current) != 0 {
		t.Fatalf("after a change: %+v", st)
	}
	if lines := st.Lines(); lines[0] != "## Orders: src/orders.ts changed in "+change {
		t.Errorf("lines = %q", lines)
	}
	if w := AsBuiltWarning(ctx, dir, "demo-app"); w != AsBuiltPath+" has 4 stale section(s) (Orders · Auth · Exports · Keys); see hrk project adopt stale demo-app" {
		t.Errorf("warning = %q", w)
	}

	// A branch changes the behaviour and its description, with built-on
	// the merge base and the description committed last; it is squash
	// merged and the branch is gone. Its own change is not stale.
	run(t, dir, "switch", "-q", "-c", "feat")
	writeFile(t, dir, "src/orders.ts", "pay(card, wallet)\n")
	run(t, dir, "commit", "-q", "-am", "feat: wallet")
	branchHead := run(t, dir, "rev-parse", "HEAD")
	mergeBase := run(t, dir, "merge-base", "HEAD", "main")
	writeFile(t, dir, AsBuiltPath, describe(mergeBase))
	run(t, dir, "commit", "-q", "-am", "docs: as built for the wallet")
	run(t, dir, "switch", "-q", "main")
	run(t, dir, "merge", "-q", "--squash", "feat")
	run(t, dir, "commit", "-q", "-m", "feat: wallet (#12)")
	run(t, dir, "branch", "-q", "-D", "feat")
	run(t, dir, "reflog", "expire", "--expire=now", "--all")
	run(t, dir, "gc", "-q", "--prune=now")
	if _, err := exec.Command("git", "-C", dir, "cat-file", "-e", branchHead).CombinedOutput(); err == nil {
		t.Fatal("the branch commit survived the gc")
	}
	if st, err = CheckAsBuilt(ctx, dir); err != nil || len(st.Stale) != 0 || st.Warning != "" || st.BuiltOn != mergeBase ||
		AsBuiltWarning(ctx, dir, "demo-app") != "" {
		t.Fatalf("after a squash merge: %+v %v", st, err)
	}
	writeFile(t, dir, "src/auth/login.ts", "login(sso)\n")
	run(t, dir, "commit", "-q", "-am", "feat: sso")
	sso := run(t, dir, "rev-parse", "--short", "HEAD")
	if st, err = CheckAsBuilt(ctx, dir); err != nil || strings.Join(st.Lines(), "|") != "## Auth: src/auth changed in "+sso {
		t.Fatalf("a change after the squash: %+v %v", st.Lines(), err)
	}

	// A built-on that is no commit, such as the commit of a branch squash
	// merged and gone, or one outside HEAD's history, only warns.
	side := ""
	for _, c := range []struct{ builtOn, want string }{
		{strings.Repeat("0", 40), "built-on " + strings.Repeat("0", 40) + " of " + AsBuiltPath + " is no commit of this repository"},
		{"side", "is not in the history of HEAD"},
	} {
		if c.builtOn == "side" {
			run(t, dir, "switch", "-q", "-c", "side")
			run(t, dir, "commit", "-q", "--allow-empty", "-m", "side")
			side = run(t, dir, "rev-parse", "HEAD")
			run(t, dir, "switch", "-q", "main")
			c.builtOn = side
		}
		writeFile(t, dir, AsBuiltPath, describe(c.builtOn))
		run(t, dir, "commit", "-q", "-am", "docs: as built against "+c.builtOn)
		since := run(t, dir, "rev-parse", "HEAD")
		st, err := CheckAsBuilt(ctx, dir)
		if err != nil || !strings.Contains(st.Warning, c.want) || !strings.Contains(st.Warning, "its evidence is compared from "+since[:12]) ||
			len(st.Stale) != 0 || st.Since != since {
			t.Fatalf("built-on %s: %+v %v", c.builtOn, st, err)
		}
		if w := AsBuiltWarning(ctx, dir, "demo-app"); w != st.Warning {
			t.Errorf("warning = %q", w)
		}
	}
}

// A description that cites more evidence files than one check compares,
// on a line longer than a scanner's default buffer, is checked up to the
// cap and names the sections cut.
func TestCheckAsBuiltCapsTheEvidence(t *testing.T) {
	dir := newRepo(t)
	ctx := context.Background()
	writeFile(t, dir, "src/a.go", "package a\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "feat: a")
	var line strings.Builder
	line.WriteString("- Generated. Evidence:")
	for i := range MaxEvidenceFiles + 5 {
		fmt.Fprintf(&line, " `src/generated/module/file-%04d.go`,", i)
	}
	if line.Len() <= 64*1024 {
		t.Fatalf("the line is %d bytes", line.Len())
	}
	writeFile(t, dir, AsBuiltPath, "---\nbuilt-on: "+run(t, dir, "rev-parse", "HEAD")+"\n---\n"+
		"## Small\n- A. Evidence: `src/a.go`\n## Big\n"+line.String()+"\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "docs: as built")
	st, err := CheckAsBuilt(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Files != MaxEvidenceFiles || strings.Join(st.Cut, ",") != "Big" || strings.Join(st.Current, ",") != "Small" ||
		len(st.Missing) != 1 || len(st.Missing[0].Files) != MaxEvidenceFiles-1 {
		t.Fatalf("capped check: files %d, cut %v, current %v, missing %d", st.Files, st.Cut, st.Current, len(st.Missing))
	}
	if w := AsBuiltWarning(ctx, dir, "demo-app"); w != fmt.Sprintf("%s cites more than %d evidence files; unchecked past them: Big", AsBuiltPath, MaxEvidenceFiles) {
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
	if err != nil || !strings.Contains(got, rule) || !strings.Contains(got, "set its front matter built-on to the merge base of your branch with the base branch origin/main (git merge-base HEAD origin/main)") ||
		!strings.Contains(got, "and commit it last") {
		t.Fatalf("preamble with the description: %v\n%s", err, got)
	}
	if got, err := Preamble(task.Claude, rec, dir, RequestStage, "GCD-25", false); err != nil || strings.Contains(got, rule) {
		t.Errorf("a runner that commits nothing gets the rule: %v\n%s", err, got)
	}
}

// A value set with process set after the gap was decided is replaced by
// the decided one, and apply says which value it replaced.
func TestApplyAdoptionReplacesALaterValue(t *testing.T) {
	s, dir := decidedAdoption(t)
	ctx := context.Background()
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	if _, err := SetProcess(ctx, s, "demo-app", map[string]string{"release.process": "human set value", baseBranchKey: "main"}); err != nil {
		t.Fatal(err)
	}
	decided := "PR into main, deploy with deploy.sh; each deploy is a release"
	for _, dryRun := range []bool{true, false} {
		a, err := applyAdoption(s, dryRun)
		if err != nil || a.Values["release.process"] != decided || a.Replaced["release.process"] != "human set value" {
			t.Fatalf("dry run %v: %+v %v", dryRun, a, err)
		}
		if _, ok := a.Values["branch.base"]; ok {
			t.Errorf("dry run %v: branch.base holds the decided value already: %+v", dryRun, a.Values)
		}
	}
	values, err := CommittedProcess(ctx, dir)
	if err != nil || values["release.process"] != decided {
		t.Fatalf("committed: %v %v", values, err)
	}
	if !strings.Contains(decisionTexts(load(t, s)), "replacing the committed value of release.process") {
		t.Errorf("decisions: %s", decisionTexts(load(t, s)))
	}
}

// A dry run says apply would refuse while a runner works in the main
// checkout, as the real run does.
func TestApplyAdoptionDryRunReportsABusyCheckout(t *testing.T) {
	s, dir := decidedAdoption(t)
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	busy := &task.Task{
		Kind: "report", Agent: "claude", Title: "reverse docs", Owner: task.ProjectOwner("demo-app"),
		Project: "demo-app", Stage: AdoptDocsStage, Gate: task.GateAuto, Status: task.Running,
	}
	if err := s.Create(busy); err != nil {
		t.Fatal(err)
	}
	want := busy.ID + " (reverse docs) is running in the main checkout of demo-app"
	a, err := applyAdoption(s, true)
	if err != nil || !strings.Contains(a.Refusal, want) {
		t.Fatalf("dry run: %q %v", a.Refusal, err)
	}
	head := run(t, dir, "rev-parse", "HEAD")
	if _, err := applyAdoption(s, false); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("apply: %v", err)
	}
	if run(t, dir, "rev-parse", "HEAD") != head {
		t.Fatal("a refused apply committed")
	}
}

// Apply and the two adoption stages refuse before any commit: on a
// detached HEAD, without a team size, on a graduated project, while an
// audit runs, while the base branch about to be recorded is unknown and
// while a gap is undecided.
func TestApplyAdoptionRefusals(t *testing.T) {
	ctx := context.Background()
	stageData := func(s *state.Store, dir, stage string) error {
		d := NewStageData(load(t, s), dir, Tools{}, "", time.Now())
		return AdoptStageData(ctx, s, &d, stage, false)
	}
	cases := []struct {
		name, want string
		// dryRun is set when a dry run reports the refusal instead of
		// returning it.
		dryRun bool
		setup  func(t *testing.T, s *state.Store, dir string)
	}{
		{"detached HEAD", "is on a detached HEAD, where a commit lands on no branch", true, func(t *testing.T, _ *state.Store, dir string) {
			run(t, dir, "switch", "-q", "--detach")
		}},
		{"no team size", "project demo-app has no team size", false, func(t *testing.T, s *state.Store, _ string) {
			updateRecord(t, s, func(r *Record) { r.Team = "" })
		}},
		{"graduated", "demo-app graduated on", false, func(t *testing.T, s *state.Store, _ string) {
			updateRecord(t, s, func(r *Record) { r.Graduated = &Graduated{At: adoptedAt} })
		}},
		{"audit running", " of demo-app is running; wait for it", false, func(t *testing.T, s *state.Store, _ string) {
			auditTask(t, s, task.Running)
		}},
		{"unknown base", "branch.base names trunk, which is not a local branch of", true, func(t *testing.T, s *state.Store, _ string) {
			updateRecord(t, s, func(r *Record) { r.Adoption.Gaps[1].Value = "trunk" })
		}},
		{"undecided gap", "undecided adoption gap(s) (A2)", false, func(t *testing.T, s *state.Store, _ string) {
			updateRecord(t, s, func(r *Record) {
				r.Adoption.Gaps[1].Choice, r.Adoption.Gaps[1].Value, r.Adoption.Gaps[1].At = "", "", time.Time{}
			})
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, dir := decidedAdoption(t)
			run(t, dir, "switch", "-q", "-c", "chore/adopt")
			c.setup(t, s, dir)
			head, before := run(t, dir, "rev-parse", "HEAD"), recordJSON(t, s)
			a, err := applyAdoption(s, true)
			if c.dryRun {
				if err != nil || !strings.Contains(a.Refusal, c.want) {
					t.Fatalf("dry run: %q %v", a.Refusal, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("dry run: %v", err)
			}
			if _, err := applyAdoption(s, false); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("apply: %v", err)
			}
			if run(t, dir, "rev-parse", "HEAD") != head || recordJSON(t, s) != before {
				t.Fatal("a refused apply changed something")
			}
			if c.name == "no team size" || c.name == "unknown base" {
				return // the stages read neither the team size nor a base about to be recorded
			}
			for _, stage := range []string{AdoptDocsStage, AdoptBaselineStage} {
				if err := stageData(s, dir, stage); err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("%s: %v", stage, err)
				}
			}
		})
	}
}

// When handbook apply fails after the process values were committed, apply
// says so, and running it again once the cause is fixed finishes the
// handbook and records nothing new.
func TestApplyAdoptionFinishesTheHandbookOnARerun(t *testing.T) {
	s, dir := decidedAdoption(t)
	run(t, dir, "switch", "-q", "-c", "chore/adopt")
	arch := "handbook/foundation/architecture.md"
	writeFile(t, dir, arch, "# Architecture\n")
	a, err := applyAdoption(s, false)
	if err == nil || a.ProcessCommit == "" || !strings.Contains(err.Error(), "not adopted: "+arch+" not committed") ||
		!strings.Contains(err.Error(), "the process values are committed in "+shortSHA(a.ProcessCommit)+"; once the cause is fixed, run hrk project adopt apply demo-app again to finish the handbook") {
		t.Fatalf("apply with a file not committed: %+v %v", a, err)
	}
	if rec := load(t, s); rec.Handbook == HandbookVersion {
		t.Fatal("the handbook was adopted with a file not committed")
	}
	run(t, dir, "add", arch)
	run(t, dir, "commit", "-q", "-m", "docs: architecture")
	again, err := applyAdoption(s, false)
	if err != nil || len(again.Values) != 0 || again.ProcessCommit != "" || again.Handbook.Commit == "" {
		t.Fatalf("apply again: %+v %v", again, err)
	}
	if rec := load(t, s); rec.Handbook != HandbookVersion {
		t.Errorf("handbook %d after the rerun", rec.Handbook)
	}
}

// updateRecord changes the record of demo-app with f.
func updateRecord(t *testing.T, s *state.Store, f func(r *Record)) {
	t.Helper()
	if _, err := Update(s, "demo-app", func(r *Record) error { f(r); return nil }); err != nil {
		t.Fatal(err)
	}
}
