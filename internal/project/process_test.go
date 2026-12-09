package project

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// completeProcess renders a process standard that records every value
// item of team's checklist with its example.
func completeProcess(team string) string {
	data, err := RenderProcess(processValues(team, nil))
	if err != nil {
		panic(err)
	}
	return string(data)
}

// processValues returns the example of every value item of team's
// checklist, but the keys in skip.
func processValues(team string, skip []string) map[string]string {
	values := map[string]string{}
	for _, it := range Checklist {
		if it.Kind == KindValue && it.Level(team) != "" && !slices.Contains(skip, it.Key) {
			values[it.Key] = it.Example
		}
	}
	return values
}

// teamProject registers the repository at dir as demo-app with team and
// commits a spec with the process values given.
func teamProject(t *testing.T, team string, values map[string]string) (*state.Store, state.Project, string) {
	t.Helper()
	dir := newRepo(t)
	s := openStore(t)
	p, _, err := Register(context.Background(), s, dir, "", "", team)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, SpecPath, specText(1, "lite"))
	data, err := RenderProcess(values)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ProcessPath, string(data))
	run(t, dir, "add", SpecPath, ProcessPath)
	run(t, dir, "commit", "-q", "-m", "docs(discovery): spec")
	return s, p, dir
}

func mustItem(t *testing.T, key string) ProcessItem {
	t.Helper()
	it, ok := ProcessItemByKey(key)
	if !ok {
		t.Fatalf("no checklist item %s", key)
	}
	return it
}

func gapKeys(gaps []ProcessGap) []string {
	keys := make([]string, len(gaps))
	for i, g := range gaps {
		keys[i] = g.Item.Key
	}
	return keys
}

func checklistKeys(team, level string) []string {
	var keys []string
	for _, it := range Checklist {
		if it.Level(team) == level {
			keys = append(keys, it.Key)
		}
	}
	return keys
}

func TestProcessChecklistScalesWithTeam(t *testing.T) {
	for _, c := range []struct {
		team                   string
		required, recommended  []string
		absent                 []string
		nRequired, nRecommends int
	}{
		{
			TeamSolo,
			[]string{"repo.host", "branch.pattern", "commit.format", "ci.checks", "dod", "files.agents", "files.architecture", "files.conventions", "files.test-strategy", "files.pr-template"},
			[]string{"branch.model", "branch.protection", "pr.title", "review.process", "release.process", "files.workflow", "files.adr"},
			[]string{"jira.board", "jira.key", "jira.ticket-pattern", "jira.statuses", "jira.ticket.discovery", "hooks", "files.codeowners", "files.onboarding", "files.review", "files.release", "files.runbooks"},
			10, 7,
		},
		{
			TeamSmall,
			[]string{"jira.board", "jira.key", "jira.ticket-pattern", "jira.statuses", "branch.model", "branch.protection", "pr.title", "review.process", "files.workflow"},
			[]string{"jira.ticket.discovery", "release.process", "hooks", "files.adr", "files.onboarding", "files.review", "files.release", "files.runbooks"},
			[]string{"files.codeowners"},
			19, 8,
		},
		{
			TeamLarge,
			[]string{"files.codeowners", "review.owners", "review.process", "release.process", "files.adr", "files.onboarding", "files.review", "files.release"},
			[]string{"jira.ticket.discovery", "hooks", "files.runbooks"},
			nil,
			26, 3,
		},
	} {
		req, rec := checklistKeys(c.team, LevelRequired), checklistKeys(c.team, LevelRecommended)
		for _, k := range c.required {
			if !slices.Contains(req, k) {
				t.Errorf("%s: %s is not required", c.team, k)
			}
		}
		for _, k := range c.recommended {
			if !slices.Contains(rec, k) {
				t.Errorf("%s: %s is not recommended", c.team, k)
			}
		}
		for _, k := range c.absent {
			if it, _ := ProcessItemByKey(k); it.Level(c.team) != "" {
				t.Errorf("%s: %s is on the checklist as %s", c.team, k, it.Level(c.team))
			}
		}
		if len(req) != c.nRequired || len(rec) != c.nRecommends {
			t.Errorf("%s: %d required %v, %d recommended %v", c.team, len(req), req, len(rec), rec)
		}
	}
	keys := map[string]bool{}
	for _, it := range Checklist {
		if keys[it.Key] || it.Title == "" || (it.Kind == KindValue) == (it.Example == "") || (it.Kind == KindFile) == (len(it.Paths) == 0) {
			t.Errorf("checklist item %+v is duplicated or incomplete", it)
		}
		keys[it.Key] = true
	}
}

func TestProcessCheckListsMissingItems(t *testing.T) {
	values := processValues(TeamSmall, []string{"jira.key", "dod", "release.process", "hooks"})
	_, p, dir := teamProject(t, TeamSmall, values)
	rec := NewRecord("demo-app")
	rec.Team = TeamSmall
	c, err := CheckProcess(context.Background(), dir, rec)
	if err != nil {
		t.Fatal(err)
	}
	if got := gapKeys(c.Required()); !slices.Equal(got, []string{"jira.key", "dod"}) {
		t.Errorf("required missing = %v", got)
	}
	if got := gapKeys(c.Recommended()); !slices.Equal(got, []string{"release.process", "hooks"}) {
		t.Errorf("recommended missing = %v", got)
	}
	if got := gapKeys(c.Pending); !slices.Contains(got, "files.agents") || !slices.Contains(got, "files.runbooks") || slices.Contains(got, "files.codeowners") {
		t.Errorf("pending = %v", got)
	}
	if err := c.Err(); err == nil || !strings.Contains(err.Error(), "misses 2 required item(s): jira.key, dod") ||
		!strings.Contains(err.Error(), "hrk project process set --project "+p.Name) {
		t.Errorf("err = %v", err)
	}
	if w := c.Warning(); !strings.Contains(w, "release.process, hooks") {
		t.Errorf("warning = %q", w)
	}
	if got := c.Summary(); got != "small team: 2 required and 2 recommended item(s) missing; M0 writes 11 file(s)" {
		t.Errorf("summary = %q", got)
	}
	lines := strings.Join(c.Lines(), "\n")
	for _, want := range []string{"required    jira.key: Jira project key, such as \"ABC\"", "recommended hooks:", "M0 writes   files.agents:"} {
		if !strings.Contains(lines, want) {
			t.Errorf("lines lack %q:\n%s", want, lines)
		}
	}

	solo := rec
	solo.Team = TeamSolo
	if c, err := CheckProcess(context.Background(), dir, solo); err != nil || !slices.Equal(gapKeys(c.Required()), []string{"dod"}) ||
		!slices.Equal(gapKeys(c.Recommended()), []string{"release.process"}) {
		t.Errorf("a solo team needs no Jira: %v %v", gapKeys(c.Missing), err)
	}
	none := rec
	none.Team = ""
	if c, err := CheckProcess(context.Background(), dir, none); err != nil || c.Err() == nil || !strings.Contains(c.Err().Error(), "hrk project team <solo|small|large> --project demo-app") {
		t.Errorf("no team: %v %v", c.Err(), err)
	}
}

func TestProcessFilesCountOnceTheScaffoldIsDone(t *testing.T) {
	_, _, dir := teamProject(t, TeamLarge, processValues(TeamLarge, nil))
	rec := NewRecord("demo-app")
	rec.Team = TeamLarge
	check := func() ProcessCheck {
		t.Helper()
		c, err := CheckProcess(context.Background(), dir, rec)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c := check(); c.Err() != nil || len(c.Missing) != 0 || len(c.Pending) != 12 {
		t.Fatalf("before M0: missing %v pending %v", gapKeys(c.Missing), gapKeys(c.Pending))
	}
	rec.Milestones = []Milestone{{ID: ScaffoldMilestone, Title: scaffoldTitle, Status: MilestoneDone}}
	// Before the project adopts the handbook layout, a missing handbook
	// file only warns; the other files keep their level.
	hint := "the handbook layout is not adopted, so missing handbook files only warn; see what adopting it adds with: hrk project handbook apply demo-app --dry-run"
	c := check()
	if got := gapKeys(c.Required()); !slices.Equal(got, []string{"files.agents", "files.pr-template", "files.codeowners"}) || len(c.Recommended()) != 9 {
		t.Fatalf("after M0, not adopted: required %v recommended %v", got, gapKeys(c.Recommended()))
	}
	if !strings.Contains(strings.Join(c.Lines(), "\n"), hint) || !strings.Contains(c.Warning(), "files.architecture") {
		t.Errorf("not adopted: lines %q warning %q", c.Lines(), c.Warning())
	}
	rec.Handbook = HandbookVersion
	c = check()
	if len(c.Required()) != 11 || !slices.Equal(gapKeys(c.Recommended()), []string{"files.runbooks"}) || len(c.Pending) != 0 {
		t.Fatalf("after M0, adopted: required %v recommended %v", gapKeys(c.Required()), gapKeys(c.Recommended()))
	}
	if strings.Contains(strings.Join(c.Lines(), "\n"), hint) || !strings.Contains(c.Err().Error(), "files.architecture") {
		t.Errorf("adopted: lines %q err %v", c.Lines(), c.Err())
	}
	writeFile(t, dir, "AGENTS.md", "# rules\n")
	writeFile(t, dir, ".bitbucket/pull_request_template.md", "## What\n")
	writeFile(t, dir, "handbook/adr/0001-x.md", "# ADR\n")
	writeFile(t, dir, "docs/code-standards.md", "# conventions\n")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", "docs: standard")
	values := processValues(TeamLarge, nil)
	values["files.conventions"] = "docs/code-standards.md"
	values["files.codeowners"] = "OWNERS"
	data, err := RenderProcess(values)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ProcessPath, string(data))
	run(t, dir, "commit", "-q", "-am", "docs(process): paths")
	got := gapKeys(check().Missing)
	if want := []string{"files.architecture", "files.test-strategy", "files.workflow", "files.codeowners", "files.onboarding", "files.review", "files.release", "files.runbooks"}; !slices.Equal(got, want) {
		t.Errorf("missing = %v, want %v", got, want)
	}
	if c := check(); !strings.Contains(strings.Join(c.Lines(), "\n"), "files.codeowners: code owners who must review their areas (at OWNERS)") {
		t.Errorf("a recorded path replaces the usual ones:\n%s", strings.Join(c.Lines(), "\n"))
	}
}

func TestApproveSpecNeedsTheRequiredProcess(t *testing.T) {
	s, _, dir := teamProject(t, TeamSmall, processValues(TeamSmall, []string{"jira.key", "jira.board", "hooks"}))
	_, err := decide(s, GateSpec, "approve")
	if err == nil || !strings.Contains(err.Error(), "misses 2 required item(s): jira.board, jira.key") {
		t.Fatalf("approve with missing items: %v", err)
	}
	if g := load(t, s).Gates.Spec; g.Status != "" {
		t.Fatalf("a refused approval recorded %+v", g)
	}
	if _, err := decide(s, GateSpec, "changes"); err != nil {
		t.Fatalf("requesting changes needs no process: %v", err)
	}
	commitSpec := func() {
		writeFile(t, dir, SpecPath, specText(2, "lite"))
		run(t, dir, "commit", "-q", "-am", "docs(discovery): spec v2")
	}
	commitSpec()
	set, err := SetProcess(context.Background(), s, "demo-app", map[string]string{"jira.key": "ABC", "jira.board": "https://example.atlassian.net/jira/software/projects/ABC/boards/1"})
	if err != nil || set.Commit == "" || set.Check.Err() != nil {
		t.Fatalf("set: %+v %v", set, err)
	}
	if got := gapKeys(set.Check.Recommended()); !slices.Equal(got, []string{"hooks"}) {
		t.Errorf("recommended missing after set = %v", got)
	}
	if d, err := decide(s, GateSpec, "approve"); err != nil || d.Status != GateApproved {
		t.Fatalf("approve with only a recommended item missing: %+v %v", d, err)
	}
}

func TestScaffoldStartNeedsTheRequiredProcess(t *testing.T) {
	s, p := litePackWaived(t)
	if _, err := SetTeam(s, "demo-app", TeamLarge); err != nil {
		t.Fatal(err)
	}
	_, _, err := start(s, p, ScaffoldMilestone)
	if err == nil || !strings.Contains(err.Error(), "milestone M0: the process standard of demo-app (large team) misses 5 required item(s): jira.board, jira.key, jira.ticket-pattern, jira.statuses, review.owners;") {
		t.Fatalf("start M0 with missing items: %v", err)
	}
	if ms := load(t, s).Milestones; len(ms) != 0 {
		t.Fatalf("a refused start changed the roadmap: %+v", ms)
	}
	if _, err := SetProcess(context.Background(), s, "demo-app", processValues(TeamLarge, []string{"hooks"})); err != nil {
		t.Fatal(err)
	}
	if m, _, err := start(s, p, ScaffoldMilestone); err != nil || m.Status != MilestoneInProgress {
		t.Fatalf("start M0 with only a recommended item missing: %+v %v", m, err)
	}
}

func TestSetProcessRecordsAndCommitsOnlyItsFile(t *testing.T) {
	s, p, dir := teamProject(t, TeamSolo, nil)
	writeFile(t, dir, "notes.txt", "staged elsewhere\n")
	run(t, dir, "add", "notes.txt")
	before := commitCount(t, dir)
	set, err := SetProcess(context.Background(), s, p.Name, map[string]string{"repo.host": "github", "dod": "tests | docs"})
	if err != nil || set.Commit == "" {
		t.Fatalf("set: %+v %v", set, err)
	}
	if commitCount(t, dir) != before+1 {
		t.Error("set made more than one commit")
	}
	if got := run(t, dir, "show", "--name-only", "--format=%s", "HEAD"); got != "docs(process): record dod, repo.host\n\n"+ProcessPath {
		t.Errorf("commit = %q", got)
	}
	if got := run(t, dir, "diff", "--cached", "--name-only"); got != "notes.txt" {
		t.Errorf("other staged changes = %q", got)
	}
	values, err := CommittedProcess(context.Background(), dir)
	if err != nil || values["repo.host"] != "github" || values["dod"] != "tests | docs" {
		t.Fatalf("committed values = %v %v", values, err)
	}
	if body := run(t, dir, "show", "HEAD:"+ProcessPath); !strings.Contains(body, "| `dod` | definition of done, or the document that holds it | required | required | required | tests \\| docs |") {
		t.Errorf("table:\n%s", body)
	}
	if set, err := SetProcess(context.Background(), s, p.Name, map[string]string{"repo.host": "github"}); err != nil || set.Commit != "" {
		t.Errorf("an unchanged value committed: %+v %v", set, err)
	}
	if _, err := SetProcess(context.Background(), s, p.Name, map[string]string{"dod": ""}); err != nil {
		t.Fatal(err)
	}
	if values, _ := CommittedProcess(context.Background(), dir); values["dod"] != "" || values["repo.host"] != "github" {
		t.Errorf("an empty value did not remove only its key: %v", values)
	}
}

func TestParseProcessValuesRefusals(t *testing.T) {
	good, err := ParseProcessValues([]string{"jira.key=ABC", "branch.pattern = feat/ABC-<n>-<slug>", "files.pr-template=.bitbucket/pull_request_template.md", "dod="})
	if err != nil || good["branch.pattern"] != "feat/ABC-<n>-<slug>" || good["dod"] != "" || len(good) != 4 {
		t.Fatalf("good values = %v %v", good, err)
	}
	for _, c := range []struct{ arg, want string }{
		{"jira.board", "want key=value"},
		{"jira.boards=x", `unknown process key "jira.boards"`},
		{"jira.key=abc", "want the project key"},
		{"jira.board=https://lan:fake-secret-1234@example.atlassian.net/b", "jira.board looks like it holds a secret"},
		{"ci.checks=token=hunter2hunter2", "ci.checks looks like it holds a secret"},
		{"jira.board=https://example.atlassian.net/b?token=hunter2hunter2", "jira.board looks like it holds a secret"},
		{"jira.board=ssh://git:hunter2hunter2@example.com/a.git", "jira.board looks like it holds a secret"},
		{"ghp_" + strings.Repeat("a1B2", 9), `want key=value`},
		{"dod=" + strings.Repeat("x", 301), "longer than 300"},
		{"files.agents=/etc/AGENTS.md", "want a clean path"},
		{"files.agents=../AGENTS.md", "want a clean path"},
		{"files.adr=handbook/adr/", "want a clean path"},
	} {
		if _, err := ParseProcessValues([]string{c.arg}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%.40s: %v, want %q", c.arg, err, c.want)
		} else if strings.Contains(err.Error(), "fake-secret") || strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "a1B2a1B2") {
			t.Errorf("the error echoes the secret: %v", err)
		}
	}
	links, err := ParseProcessValues([]string{
		"dod=https://docs.google.com/document/d/1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms/edit",
		"review.process=https://drive.google.com/drive/folders/1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms",
		"release.process=ssh://git@bitbucket.org/acme/app.git",
	})
	if err != nil || len(links) != 3 {
		t.Errorf("document and ssh links refused: %v %v", links, err)
	}
	if _, err := ParseProcessValues([]string{"dod=a", "dod=b"}); err == nil {
		t.Error("a key given twice was taken")
	}
	if _, err := ParseProcessValues(nil); err == nil {
		t.Error("no values were taken")
	}
}

func TestProcessRoundTrip(t *testing.T) {
	values := map[string]string{"jira.key": "ABC", "future.key": "kept", "ci.checks": "lint: yes, tests"}
	data, err := RenderProcess(values)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseProcess(data)
	if err != nil || len(got) != 3 || got["ci.checks"] != "lint: yes, tests" || got["future.key"] != "kept" {
		t.Fatalf("round trip = %v %v\n%s", got, err, data)
	}
	if _, err := ParseProcess([]byte("# no front matter\n")); err == nil {
		t.Error("a file without front matter parsed")
	}
}

func TestRegisterAndCreateTakeATeam(t *testing.T) {
	dir := newRepo(t)
	if _, _, err := Register(context.Background(), openStore(t), dir, "", "", "huge"); err == nil || !strings.Contains(err.Error(), `team "huge"`) {
		t.Fatalf("register with a bad team: %v", err)
	}
	s := openStore(t)
	if _, rec, err := Register(context.Background(), s, dir, "", "", TeamSmall); err != nil || rec.Team != TeamSmall {
		t.Fatalf("register: %+v %v", rec, err)
	}
	rec, err := SetTeam(s, "demo-app", TeamLarge)
	if err != nil || rec.Team != TeamLarge || !strings.Contains(rec.Decisions[len(rec.Decisions)-1].Text, "team size set to large") {
		t.Fatalf("set team: %+v %v", rec, err)
	}
	if rec, err := SetTeam(s, "demo-app", TeamLarge); err != nil || rec.Pending != load(t, s).Pending {
		t.Errorf("setting the same team again: %v", err)
	}
	if _, err := SetTeam(s, "demo-app", "medium"); err == nil {
		t.Error("set an unknown team")
	}
	if _, err := Commit(context.Background(), s, "demo-app", "docs(project): records"); err != nil {
		t.Fatal(err)
	}
	if _, rec, err := Register(context.Background(), openStore(t), dir, "", "", ""); err != nil || rec.Team != TeamLarge {
		t.Errorf("register imported team %q: %v", rec.Team, err)
	}
	o := ideaOptions(scratch(t))
	o.Team = "medium"
	if _, err := Create(context.Background(), openStore(t), &fakeWorkspaces{}, o); err == nil || !strings.Contains(err.Error(), `team "medium"`) {
		t.Errorf("new with a bad team: %v", err)
	}
}

func TestStatusListsTheProcessAndAsksForItFirst(t *testing.T) {
	reg := state.Project{Name: "demo-app", Path: "/work/demo-app"}
	rec := NewRecord("demo-app")
	rec.Team = TeamSmall
	missing := ProcessCheck{Project: "demo-app", Team: TeamSmall, Missing: []ProcessGap{
		{Item: mustItem(t, "jira.key"), Level: LevelRequired},
		{Item: mustItem(t, "hooks"), Level: LevelRecommended},
	}}
	specDone := []*task.Task{{ID: "t9", Project: "demo-app", Stage: "spec", Status: task.Done}}
	r := Status(&rec, reg, specDone, startedAt)
	r.Process = &missing
	text := r.Text()
	for _, want := range []string{
		"process: small team: 1 required and 1 recommended item(s) missing\n",
		"  required    jira.key: Jira project key, such as \"ABC\"\n",
		"  recommended hooks: local git hooks and what they check",
		"next: spec done; before it can be approved, the process standard misses 1 required item(s) (jira.key): ask the user for every missing value, recommended ones too, in one message, then record them: hrk project process set --project demo-app key=value ...",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("status lacks %q:\n%s", want, text)
		}
	}
	complete := ProcessCheck{Project: "demo-app", Team: TeamSmall}
	r.Process = &complete
	if next := r.Next(); !strings.Contains(next, "approve spec") {
		t.Errorf("next with a complete process = %q", next)
	}
	noTeam := ProcessCheck{Project: "demo-app"}
	r.Process = &noTeam
	if next := r.Next(); !strings.Contains(next, "ask the user for the team size") || !strings.Contains(next, "hrk project team <solo|small|large> --project demo-app") {
		t.Errorf("next without a team = %q", next)
	}
	r.Process, r.ProcessErr = nil, "process.md front matter is not closed"
	if text := r.Text(); !strings.Contains(text, "process: cannot be read: process.md front matter is not closed\n") {
		t.Errorf("status of an unreadable process:\n%s", text)
	}

	waived := rec
	waived.Gates.Spec = Gate{Status: GateApproved, Version: "v1"}
	waived.Gates.Pack = Gate{Waived: true}
	r = Status(&waived, reg, nil, startedAt)
	r.Process = &missing
	if next := r.Next(); !strings.HasPrefix(next, "before M0 starts, the process standard misses 1 required item(s)") {
		t.Errorf("next before M0 = %q", next)
	}
}

func TestScaffoldPromptCarriesTheProcessChecklist(t *testing.T) {
	stage, err := LoadStage("m0")
	if err != nil {
		t.Fatal(err)
	}
	rec := NewRecord("demo-app")
	rec.Team = TeamLarge
	d := milestoneStageData(rec)
	got, err := stage.Render(task.Claude, d)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"read the approved handbook/product/discovery/spec.md, handbook/foundation/, handbook/adr/ and " + ProcessPath + " first",
		"recorded for this large team",
		"The process checklist for a large team:\n- repo.host (required value):",
		"- files.codeowners (required file): code owners who must review their areas; usually at CODEOWNERS or",
		"- hooks (recommended value)",
		"holding the ticket key when jira.key is set",
	} {
		if !strings.Contains(strings.ToLower(got), strings.ToLower(want)) {
			t.Errorf("m0 prompt lacks %q:\n%s", want, got)
		}
	}
	rec.Team = TeamSolo
	if got, _ := stage.Render(task.Claude, milestoneStageData(rec)); strings.Contains(got, "files.codeowners") || strings.Contains(got, "jira.key (") {
		t.Errorf("a solo prompt lists items off its checklist:\n%s", got)
	}
}

func TestSetProcessMergesIntoTheCommittedCopy(t *testing.T) {
	s, p, dir := teamProject(t, TeamSolo, map[string]string{"dod": "kept"})
	writeFile(t, dir, ProcessPath, "---\nvalues:\n  dod: edited by hand\n---\n")
	if _, err := SetProcess(context.Background(), s, p.Name, map[string]string{"repo.host": "github"}); err != nil {
		t.Fatal(err)
	}
	values, _ := CommittedProcess(context.Background(), dir)
	if values["dod"] != "kept" || values["repo.host"] != "github" {
		t.Errorf("values = %v, want the committed dod kept", values)
	}
	if err := os.Remove(filepath.Join(dir, ProcessPath)); err != nil {
		t.Fatal(err)
	}
	if _, err := SetProcess(context.Background(), s, p.Name, map[string]string{"branch.pattern": "feat/<slug>"}); err != nil {
		t.Fatal(err)
	}
	if values, _ := CommittedProcess(context.Background(), dir); values["dod"] != "kept" || values["branch.pattern"] != "feat/<slug>" {
		t.Errorf("a deleted working copy dropped values: %v", values)
	}
}

func TestPRTemplateNeedsAForgeHost(t *testing.T) {
	s, p, dir := teamProject(t, TeamSolo, map[string]string{"repo.host": "none"})
	_ = s
	rec := Record{Name: p.Name, Team: TeamSolo, Milestones: []Milestone{{ID: ScaffoldMilestone, Status: MilestoneDone}}}
	c, err := CheckProcess(context.Background(), dir, rec)
	if err != nil {
		t.Fatal(err)
	}
	if got := gapKeys(c.Missing); slices.Contains(got, "files.pr-template") || !slices.Contains(got, "files.agents") {
		t.Errorf("missing = %v, want the PR template off the list for host none", got)
	}
}
