package project

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/khuebt/herdr-runner-kit/internal/task"
	"github.com/khuebt/herdr-runner-kit/skill"
)

func TestNeutralFindings(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"<!-- written by herdr-runner-kit from its project record -->", "names the tool"},
		{"record values with hrk project process set", "names the tool"},
		{"herdr main session coordinates agent work", "names the tool"},
		{"audit t2083 found 4 gaps", "names a runner task id"},
		{"reviewed by runner t12", "names a runner task id"},
		{"Runner t12 wrote it", "names a runner task id"},
		{"from the audit (t2083)", "names a runner task id"},
		{"see runner-t2083 for the log", "names a runner task id"},
		{"see ~/.local/state/x/tasks/t3/out/audit.md", "holds a home path"},
		{"the report is at /home/ken/.local/state/out/audit.md", "holds a home path"},
		{"cloned into /home/ken/Work/shop", "holds a home path"},
		{"cache at /root/.npm", "holds a home path"},
		{`the setup at C:\Users\ken\shop`, "holds a home path"},
		{"under /Users/ken/projects/shop", "holds a home path"},
		{"deploy with deploy.sh; process survey, 2026-12-11", ""},
		{"pnpm lint passes; T-shirt sizes t2 and t3 shirts", ""},
		{"the shrkey and therdrum words, src/home/page.tsx", ""},
		{"Task T1: set up the DB; review T3 of the plan", ""},
		{"the app redirects to /home/feed and `/home/settings`", ""},
		{"the route /home/ken/profile shows a user", ""},
	} {
		got := ""
		if f := NeutralFindings("x.md", c.text); len(f) > 0 {
			got = f[0].What
		}
		if got != c.want {
			t.Errorf("%q: %q, want %q", c.text, got, c.want)
		}
	}
}

// neutralRecordFixture is a live project whose record holds decision
// lines written before the records were tool-neutral, task ids the kit's
// own record keeps, adoption gaps and a planned milestone.
func neutralRecordFixture() Record {
	rec := NewRecord("demo-app")
	rec.Mode, rec.Team, rec.Handbook = ModeLive, TeamSmall, HandbookVersion
	rec.Adoption = &Adoption{Commit: "0123456789abcdef0123456789abcdef01234567", At: adoptedAt, Gaps: []Gap{
		{
			ID: "A1", Area: "release.process", Documented: "nothing", Actual: "tags on main", Evidence: "process survey, 2026-12-11",
			Options: []string{GapKeep, GapMove}, Recommended: GapKeep, Proposed: "tag vX.Y.Z on main", Choice: GapKeep, Value: "tag vX.Y.Z on main", At: adoptedAt,
		},
		{
			ID: "A2", Area: "deploy", Documented: "nothing", Actual: "none", Evidence: "facts", Options: []string{GapKeep, GapSkip},
			Recommended: GapSkip, Choice: GapSkip, At: adoptedAt,
		},
	}}
	rec.Milestones = []Milestone{{
		ID: "M1", Title: "Exports", Status: "planned", Planned: adoptedAt.Add(30 * 24 * time.Hour),
		Features: []Feature{{ID: "F1", Title: "CSV export"}},
	}}
	rec.Requests = []Request{{
		Key: "GCD-31", Title: "Filter chats", Class: "small", Route: RouteFix, Status: RequestInProgress, Opened: adoptedAt,
		Branch: "GCD-31-filter", Tasks: []string{"t41"},
	}}
	rec.Decisions = []Decision{
		{At: adoptedAt, Text: "project created (hrk new)"},
		{At: adoptedAt, Text: "adopted the standard handbook layout (hrk project handbook apply, 7 file(s) changed)"},
		{At: adoptedAt, Text: "adopted as a live project at 0123456789ab (hrk project adopt finish)"},
		{At: adoptedAt, Text: "request GCD-31 started (small, fix) as t41 on branch GCD-31-filter from main, reviewed by t42, again after t40 by Lan"},
		{At: adoptedAt, Text: "request GCD-31: review t43 queued for runner t41 of phase P1 of initiative chat-filter (risk paths)"},
		{At: adoptedAt, Text: "request GCD-32 runs phase P2 of initiative chat-filter as t44 on branch GCD-32-api from main"},
		{At: adoptedAt, Text: "adoption gap value corrected by Lan: A1"},
		{At: adoptedAt, Text: "spec approved by Lan: covers Task T1-T4; review T3 of the plan"},
	}
	return rec
}

// The rendered records and the process standard are what the kit commits
// into a project's repository: their goldens hold no tool name, runner
// task id or home path.
func TestRenderedRecordsGolden(t *testing.T) {
	rec := neutralRecordFixture()
	for name, rel := range map[string]string{
		"records-project.golden":   SnapshotPath,
		"records-decisions.golden": DecisionsPath,
		"records-roadmap.golden":   RoadmapPath,
		"records-backlog.golden":   BacklogPath,
	} {
		golden(t, name, render(t, rec, rel))
	}
	values := map[string]string{
		"repo.host": "github", "branch.base": "main", "branch.pattern": "GCD-<n>-<slug>", "commit.format": "GCD-<n> type(scope): subject",
		"release.notes": "kit", "ci.checks": "pnpm lint, pnpm test and pnpm build in CI on every pull request",
	}
	data, err := RenderProcess(values)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "process.golden", string(data))
	// The kit's own record keeps the task ids.
	if !strings.Contains(rec.Decisions[3].Text, "as t41") {
		t.Errorf("the record lost its task id: %q", rec.Decisions[3].Text)
	}
}

// runnerCommandLines are template lines that hand a runner a kit command
// to run; they never reach the repository.
var runnerCommandLines = map[string]string{
	"stages/close.md": "hrk events --learning",
	"stages/pack.md":  "hrk doctor --tools",
}

// Every golden file, every template under the kit-only folder (the
// handbook templates the kit copies into a repository, the stage
// templates and the runner preamble) and the rendered adoption stages
// are tool-neutral.
func TestCommittedTextIsToolNeutral(t *testing.T) {
	goldens, err := filepath.Glob(filepath.Join("testdata", "*.golden"))
	if err != nil || len(goldens) < 5 {
		t.Fatalf("goldens = %v %v", goldens, err)
	}
	for _, p := range goldens {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range NeutralFindings(p, string(data)) {
			t.Errorf("%s", f)
		}
	}
	scanned := 0
	err = fs.WalkDir(skill.Files, skill.KitOnlyDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".md" {
			return err
		}
		data, err := skill.Files.ReadFile(p)
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(p, skill.KitOnlyDir+"/")
		lines := strings.Split(string(data), "\n")
		for _, f := range NeutralFindings(rel, string(data)) {
			if allow, ok := runnerCommandLines[rel]; ok && f.What == "names the tool" && strings.Contains(lines[f.Line-1], allow) {
				continue
			}
			t.Errorf("%s", f)
		}
		scanned++
		return nil
	})
	if err != nil || scanned < 30 {
		t.Fatalf("scanned %d templates: %v", scanned, err)
	}

	rec := neutralRecordFixture()
	for _, name := range []string{AdoptAuditStage, AdoptDocsStage, AdoptBaselineStage} {
		stage := mustStage(t, name)
		d := NewStageData(rec, "/srv/demo-app", Tools{}, "", adoptedAt)
		d.DefaultBranch, d.AuditReport = "main", "audit.md"
		if d.DocTemplate, err = adoptionTemplate(map[string]string{AdoptDocsStage: AsBuiltPath, AdoptBaselineStage: AdoptionPath}[name]); name == AdoptAuditStage {
			d.DocTemplate, err = "", nil
		}
		if err != nil {
			t.Fatal(err)
		}
		got, err := stage.Render(task.Claude, d)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range NeutralFindings(name, got) {
			t.Errorf("rendered %s", f)
		}
		pre, err := Preamble(task.Claude, rec, "/srv/demo-app", name, "", false)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range NeutralFindings(name+" preamble", pre) {
			t.Errorf("rendered %s", f)
		}
	}
}

// project check lists the handbook lines committed at HEAD that are not
// tool-neutral, and nothing outside the handbook.
func TestCheckNeutral(t *testing.T) {
	dir := newRepo(t)
	ctx := context.Background()
	if found, err := CheckNeutral(ctx, dir, ""); err != nil || len(found) != 0 {
		t.Fatalf("no handbook: %v %v", found, err)
	}
	writeFile(t, dir, "handbook/product/adoption.md", "# Adoption\n\nChecks ran with herdr-runner-kit heavy -- pnpm lint.\nSource: audit t2083, out folder ~/.local/state/x.\nT-shirt t2 sizes.\n")
	writeFile(t, dir, "handbook/foundation/process.md", "# Process\n\nNothing to see.\n")
	writeFile(t, dir, "docs/tools.md", "We use hrk and herdr in our own docs.\n")
	writeFile(t, dir, "handbook/product/a:b.md", "# A\n\nRun by hrk.\n")
	writeFile(t, dir, "handbook/product/thiết-kế.md", "# Thiết kế\n\nherdr\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "docs: handbook")
	found, err := CheckNeutral(ctx, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range found {
		got = append(got, f.String())
	}
	want := "handbook/product/a:b.md:3 names the tool|handbook/product/adoption.md:3 names the tool|" +
		"handbook/product/adoption.md:4 names a runner task id, holds a home path|handbook/product/thiết-kế.md:3 names the tool"
	if strings.Join(got, "|") != want {
		t.Errorf("findings = %q, want %q", strings.Join(got, "|"), want)
	}
}

// A server path in a runbook the team wrote before the adoption is not
// taken for a home path; the same path added later is, and so is a tool
// name on an old line.
func TestCheckNeutralSparesHomePathsOlderThanTheAdoption(t *testing.T) {
	dir := newRepo(t)
	ctx := context.Background()
	writeFile(t, dir, "handbook/runbooks/deployment.md", "# Deploy\n\nTail ~/.pm2/pm2.log on the server.\nRun by hrk ~/.htpasswd-staging\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "docs: runbook")
	since := strings.TrimSpace(run(t, dir, "rev-parse", "HEAD"))
	writeFile(t, dir, "handbook/runbooks/deployment.md", "# Deploy\n\nTail ~/.pm2/pm2.log on the server.\nRun by hrk ~/.htpasswd-staging\nOut folder ~/.local/state/x.\nTail ~/.pm2/pm2.log on the server.\n")
	writeFile(t, dir, "handbook/product/adoption.md", "# Adoption\n\nTail ~/.pm2/pm2.log on the server.\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "docs: adoption")
	found, err := CheckNeutral(ctx, dir, since)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range found {
		got = append(got, f.String())
	}
	// A later line that repeats an old one is the kit's, as git blame says.
	want := "handbook/product/adoption.md:3 holds a home path|handbook/runbooks/deployment.md:4 names the tool|handbook/runbooks/deployment.md:5 holds a home path|handbook/runbooks/deployment.md:6 holds a home path"
	if strings.Join(got, "|") != want {
		t.Errorf("findings = %q, want %q", strings.Join(got, "|"), want)
	}
}

// A record of an earlier release holds HEAD of the adoption branch at
// finish as its adoption commit: the check counts from the point that
// branch left the base, after a merge commit, a squash or none.
func TestAdoptionBaseOfAnEarlierRecord(t *testing.T) {
	dir := newRepo(t)
	ctx := context.Background()
	fork := run(t, dir, "rev-parse", "HEAD")
	run(t, dir, "switch", "-q", "-c", "adopt")
	writeFile(t, dir, "handbook/product/adoption.md", "# Adoption\n\nOut folder ~/.local/state/x.\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "docs: adoption")
	tip := run(t, dir, "rev-parse", "HEAD")
	run(t, dir, "switch", "-q", "main")
	run(t, dir, "commit", "-q", "--allow-empty", "-m", "other work")
	rec := Record{Adoption: &Adoption{Commit: tip}}
	setOrigin := func() { run(t, dir, "update-ref", "refs/remotes/origin/main", "main") }

	setOrigin() // not merged yet
	if got := AdoptionBase(ctx, dir, rec); got != fork {
		t.Errorf("not merged: %s, want %s", got, fork)
	}
	run(t, dir, "merge", "-q", "--no-ff", "-m", "merge adopt", "adopt")
	setOrigin()
	if got := AdoptionBase(ctx, dir, rec); got != fork {
		t.Errorf("merged by a merge commit: %s, want %s", got, fork)
	}
	if found, err := CheckNeutral(ctx, dir, AdoptionBase(ctx, dir, rec)); err != nil || len(found) != 1 || found[0].What != homeWhat {
		t.Errorf("findings: %v %v", found, err)
	}
	// A commit of the mainline, as this release records, stays as it is.
	if got := AdoptionBase(ctx, dir, Record{Adoption: &Adoption{Commit: fork}}); got != fork {
		t.Errorf("a mainline adoption commit: %s, want %s", got, fork)
	}
}

// A commit point warns about the lines it is about to commit that are not
// tool-neutral, and commits them all the same.
func TestCommitPointWarnsOnToolNames(t *testing.T) {
	dir := newRepo(t)
	var warned strings.Builder
	noKeyOut = &warned
	t.Cleanup(func() { noKeyOut = os.Stderr })
	writeFile(t, dir, CharterPath, "# Charter\n\nOwned by the team.\n")
	run(t, dir, "add", CharterPath)
	if _, err := commitPaths(context.Background(), dir, "docs: charter", []string{CharterPath}); err != nil {
		t.Fatal(err)
	}
	if warned.Len() != 0 {
		t.Errorf("warned on neutral text: %q", warned.String())
	}
	writeFile(t, dir, CharterPath, "# Charter\n\nOwned by the team.\nCoordinated by the hrk main session.\n++ a line that looks like a diff header\nUpdated by herdr.\n")
	run(t, dir, "add", CharterPath)
	if _, err := commitPaths(context.Background(), dir, "docs: charter", []string{CharterPath}); err != nil {
		t.Fatal(err)
	}
	want := "warning: " + CharterPath + ":4 names the tool, about to be committed; committed text should be tool-neutral\n" +
		"warning: " + CharterPath + ":6 names the tool, about to be committed; committed text should be tool-neutral\n"
	if got := warned.String(); got != want {
		t.Errorf("warning = %q", got)
	}
}

// The committed snapshot keeps a gap's id, area, options, decision, value
// and time, not the audit's own text; it reads back, and so does one
// committed with that text before.
func TestSnapshotLeavesOutTheAuditText(t *testing.T) {
	rec := neutralRecordFixture()
	rec.Adoption.Gaps[0].Actual = "herdr-runner-kit main session coordinates agent work (AGENTS.md:12)"
	rec.Adoption.Gaps[0].Evidence = "audit t2083"
	got := render(t, rec, SnapshotPath)
	for _, bad := range []string{"documented:", "actual:", "evidence:", "proposed:", "herdr", "t2083"} {
		if strings.Contains(got, bad) {
			t.Errorf("snapshot holds %q:\n%s", bad, got)
		}
	}
	back, err := ParseSnapshot([]byte(got))
	if err != nil {
		t.Fatal(err)
	}
	if g := back.Adoption.Gaps[0]; g.ID != "A1" || g.Area != "release.process" || g.Choice != GapKeep || g.Value != "tag vX.Y.Z on main" ||
		!g.At.Equal(adoptedAt) || len(g.Options) != 2 || g.Recommended != GapKeep || g.Actual != "" {
		t.Errorf("gap read back = %+v", g)
	}
	rec.ManifestVersion = ManifestVersion
	legacy, err := yaml.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	old, err := ParseSnapshot([]byte("---\n" + string(legacy) + "---\n\n# demo-app\n"))
	if err != nil || old.Adoption.Gaps[0].Actual != rec.Adoption.Gaps[0].Actual || old.Adoption.Gaps[0].Proposed != "tag vX.Y.Z on main" {
		t.Errorf("snapshot committed with the audit text: %+v %v", old.Adoption, err)
	}
}

// A process standard an earlier release wrote opens with lines naming the
// kit; the next records commit replaces those lines alone, and leaves a
// file the user is changing as it is.
func TestRecordsCommitRefreshesAnOldProcessHeader(t *testing.T) {
	values := map[string]string{"branch.base": "main", "repo.host": "github"}
	s, _, dir := teamProject(t, TeamSolo, values)
	ctx := context.Background()
	data, err := RenderProcess(values)
	if err != nil {
		t.Fatal(err)
	}
	legacy := string(data)
	for _, l := range legacyProcessLines {
		legacy = strings.Replace(legacy, l[1], l[0], 1)
	}
	legacy += "| `team.note` | a row the user added by hand | - | - | - | kept |\n"
	writeFile(t, dir, ProcessPath, legacy)
	run(t, dir, "commit", "-q", "-am", "docs: process of an earlier release")

	// A change of the user's in the file keeps it out of the commit.
	writeFile(t, dir, ProcessPath, legacy+"draft\n")
	addDecision(t, s, "use SQLite")
	if _, err := Commit(ctx, s, "demo-app", "docs: records"); err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "show", "HEAD:"+ProcessPath); got != strings.TrimSpace(legacy) {
		t.Errorf("a file being changed was committed:\n%s", got)
	}
	writeFile(t, dir, ProcessPath, legacy)

	addDecision(t, s, "use Postgres")
	if _, err := Commit(ctx, s, "demo-app", "docs: records"); err != nil {
		t.Fatal(err)
	}
	got := run(t, dir, "show", "HEAD:"+ProcessPath)
	want := strings.Replace(strings.Replace(legacy, legacyProcessLines[0][0], processHeader, 1), legacyProcessLines[1][0], processIntro, 1)
	if got != strings.TrimSpace(want) || strings.Contains(got, "hrk") || !strings.Contains(got, "a row the user added by hand") {
		t.Errorf("process standard after the records commit:\n%s", got)
	}
	if files := run(t, dir, "show", "--name-only", "--format=", "HEAD"); !strings.Contains(files, ProcessPath) || !strings.Contains(files, DecisionsPath) {
		t.Errorf("records commit holds %q", files)
	}
	if found, err := CheckNeutral(ctx, dir, ""); err != nil || len(found) != 0 {
		t.Errorf("handbook after the refresh: %v %v", found, err)
	}
}

func TestToolNeutralityDocsNameTheScanScope(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "commands.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(data), "**Tool-neutral files.**")
	section, _, _ = strings.Cut(section, "\n\n")
	if !ok || !strings.Contains(section, "matching lines committed at HEAD in `handbook/` and in the request card folder configured by `files.requests`") {
		t.Error("docs/commands.md should name both folders in the project check neutrality scan")
	}
}
