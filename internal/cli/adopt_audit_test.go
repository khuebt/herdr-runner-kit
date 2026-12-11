package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/config"
	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// adoptRunner returns a runner whose launcher never starts, with no
// project registered, and a fresh repository on main.
func adoptRunner(t *testing.T) (*runner.Runner, string) {
	t.Helper()
	t.Setenv("HRK_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for k, v := range map[string]string{
		"GIT_AUTHOR_NAME": "t", "GIT_COMMITTER_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_EMAIL": "t@t",
	} {
		t.Setenv(k, v)
	}
	store, err := state.Open(os.Getenv("HRK_STATE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	r := runner.New(store, config.Default(), "/usr/local/bin/hrk")
	env := map[string]string{"HERDR_ENV": "1", "HERDR_WORKSPACE_ID": "w1"}
	r.Getenv = func(k string) string { return env[k] }
	r.StartLauncher = func(string) (int, error) { return 4242, nil }
	r.Notify = nil
	return r, dir
}

func adoptCmd(t *testing.T, r *runner.Runner, o adoptRun) (string, error) {
	t.Helper()
	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetContext(t.Context())
	err := adoptRepository(cmd, r, o)
	return out.String(), err
}

func TestProjectAdoptRegistersAndSpawnsTheAudit(t *testing.T) {
	r, dir := adoptRunner(t)
	if _, err := adoptCmd(t, r, adoptRun{Path: dir, Name: "demo-app"}); err == nil || !strings.Contains(err.Error(), "give the team size with --team") {
		t.Fatalf("adopt without a team: %v", err)
	}
	if list, _ := r.Store.Projects(); len(list) != 0 {
		t.Fatalf("a refused adopt registered %v", list)
	}
	if _, err := adoptCmd(t, r, adoptRun{Path: dir, Name: "demo-app", Team: "huge"}); err == nil || !strings.Contains(err.Error(), "team") {
		t.Fatalf("adopt with a bad team: %v", err)
	}
	if _, err := adoptCmd(t, r, adoptRun{Path: dir, Name: "demo-app", Team: project.TeamSmall, Agent: "bogus"}); err == nil {
		t.Fatal("adopt with a bad agent")
	}
	if list, _ := r.Store.Projects(); len(list) != 0 {
		t.Fatalf("a refused agent left a registration: %v", list)
	}

	out, err := adoptCmd(t, r, adoptRun{Path: dir, Name: "demo-app", Team: project.TeamSmall})
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := r.Store.List()
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %v, %v", tasks, err)
	}
	audit := tasks[0]
	if audit.Project != "demo-app" || audit.Stage != project.AdoptAuditStage || audit.Kind != "report" || audit.UseWorktree ||
		audit.Cwd != dir || !audit.Keep {
		t.Errorf("audit task = %+v", audit)
	}
	for _, want := range []string{"Adoption audit for project demo-app", "```untrusted-data\n", "default branch: main", "The process checklist for a small team"} {
		if !strings.Contains(audit.Prompt, want) {
			t.Errorf("audit prompt lacks %q:\n%s", want, audit.Prompt)
		}
	}
	gaps := filepath.Join(r.OutDir(audit.ID), project.GapsFile)
	for _, want := range []string{
		"registered demo-app at " + dir, audit.ID + " ", "next: when " + audit.ID + " reports done",
		"hrk project adopt decide demo-app --import-gaps " + gaps,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if rec, err := project.Load(r.Store, "demo-app"); err != nil || rec.Team != project.TeamSmall || rec.Live() {
		t.Fatalf("record = %+v, %v", rec, err)
	}

	// Run again, it keeps the registration and refuses a second audit
	// while the first has not ended.
	if _, err := adoptCmd(t, r, adoptRun{Path: dir, Team: project.TeamLarge}); err == nil ||
		!strings.Contains(err.Error(), "the adoption audit "+audit.ID+" of demo-app is") {
		t.Fatalf("a second audit: %v", err)
	}
	if _, err := adoptCmd(t, r, adoptRun{Path: dir, Team: project.TeamLarge, Agent: "bogus"}); err == nil {
		t.Fatal("adopt a registered project with a bad agent")
	}
	if rec, _ := project.Load(r.Store, "demo-app"); rec.Team != project.TeamSmall {
		t.Fatalf("a refused adopt changed the team to %q", rec.Team)
	}
	if _, err := r.Store.Update(audit.ID, func(x *task.Task) error { x.Status = task.Done; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := adoptCmd(t, r, adoptRun{Path: dir, Name: "other-app"}); err == nil || !strings.Contains(err.Error(), "registered as demo-app already") {
		t.Fatalf("adopt under another name: %v", err)
	}
	out, err = adoptCmd(t, r, adoptRun{Path: filepath.Join(dir, "."), Team: project.TeamLarge})
	if err != nil || !strings.Contains(out, "demo-app is registered already at "+dir) || strings.Contains(out, "registered demo-app at") {
		t.Fatalf("adopt a registered project: %q %v", out, err)
	}
	if rec, _ := project.Load(r.Store, "demo-app"); rec.Team != project.TeamLarge {
		t.Errorf("the team given was not recorded: %q", rec.Team)
	}

	// A separate repository inside the project's folder is not taken for
	// the project, and nothing changes.
	nested := filepath.Join(dir, "services", "api")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, nested, "init", "-q", "-b", "main")
	if _, err := adoptCmd(t, r, adoptRun{Path: nested, Team: project.TeamSolo}); err == nil ||
		!strings.Contains(err.Error(), "is a git repository of its own inside project demo-app") {
		t.Fatalf("adopt a nested repository: %v", err)
	}
	if rec, _ := project.Load(r.Store, "demo-app"); rec.Team != project.TeamLarge {
		t.Fatalf("adopting a nested repository changed the team to %q", rec.Team)
	}
	// A folder of the project's own repository is the project.
	all, _ := r.Store.List()
	for _, x := range all {
		if _, err := r.Store.Update(x.ID, func(y *task.Task) error { y.Status = task.Done; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := adoptCmd(t, r, adoptRun{Path: filepath.Join(dir, "docs")}); err != nil || !strings.Contains(out, "demo-app is registered already at "+dir) {
		t.Fatalf("adopt from a folder of the project: %q %v", out, err)
	}

	// A graduated project is refused before any audit.
	if _, err := project.Update(r.Store, "demo-app", func(rec *project.Record) error {
		rec.Graduated = &project.Graduated{At: audit.CreatedAt}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before, _ := r.Store.List()
	if _, err := adoptCmd(t, r, adoptRun{Path: dir}); err == nil || !strings.Contains(err.Error(), "graduated") {
		t.Fatalf("adopt a graduated project: %v", err)
	}
	if after, _ := r.Store.List(); len(after) != len(before) {
		t.Fatalf("a graduated project got an audit: %d tasks, was %d", len(after), len(before))
	}
	if _, err := project.Update(r.Store, "demo-app", func(rec *project.Record) error { rec.Graduated = nil; return nil }); err != nil {
		t.Fatal(err)
	}

	// A live project is not audited again.
	if _, err := project.Update(r.Store, "demo-app", func(rec *project.Record) error {
		rec.Mode, rec.Adoption = project.ModeLive, &project.Adoption{Commit: "abc1234", At: audit.CreatedAt}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := adoptCmd(t, r, adoptRun{Path: dir}); err == nil || !strings.Contains(err.Error(), "demo-app is a live project already") ||
		strings.Contains(err.Error(), "correct a recorded value") {
		t.Fatalf("adopt a live project: %v", err)
	}
}

func TestProjectAdoptDecideCommand(t *testing.T) {
	r, dir := adoptRunner(t)
	t.Setenv("HRK_TASK", "")
	if _, _, err := project.Register(t.Context(), r.Store, dir, "demo-app", "", project.TeamSolo); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), project.GapsFile)
	gaps := `gaps:
  - id: A1
    area: release.process
    documented: release/M<n> branches
    actual: PRs into main, deployed by deploy.sh
    evidence: AGENTS.md:40
    options: [keep, move]
    recommended: keep
    value: PR into main; each deploy is a release
    human: true
  - id: A2
    area: commit.format
    documented: nothing
    actual: 7 of 68 commits are conventional
    evidence: "facts: ticket keys"
    options: [keep, move]
    recommended: move
    value: "type(scope): subject [ABC-12]"
checks:
  - {command: pnpm lint, result: pass}
  - {command: pnpm test:db, result: could-not-run}
`
	if err := os.WriteFile(file, []byte(gaps), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"demo-app"}, "give --import-gaps FILE, --stdin or --accept-recommended"},
		{[]string{"demo-app", "--import-gaps", file, "--accept-recommended"}, "--import-gaps goes alone"},
		{[]string{"demo-app", "--accept-recommended"}, "holds no adoption gaps"},
		{[]string{"demo-app", "--import-gaps", filepath.Join(t.TempDir(), "none.yaml")}, "read the gaps file"},
	} {
		if _, err := runIn("", append([]string{"project", "adopt", "decide"}, c.args...)...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: err = %v, want %q", c.args, err, c.want)
		}
	}

	out, err := runIn("", "project", "adopt", "decide", "demo-app", "--import-gaps", file)
	if err != nil || !strings.Contains(out, "imported 2 adoption gap(s) into demo-app\n") ||
		!strings.Contains(out, "  A1 release.process: keep|move, recommended keep \"PR into main; each deploy is a release\", for the user\n") ||
		!strings.Contains(out, "next: ask the user to decide the gaps that are theirs (A1)") ||
		!strings.Contains(out, "checks: 2 of the repository's own, as the audit wrote them; adopt finish --run-checks runs each but the could-not-run ones") ||
		!strings.Contains(out, "\n  pnpm lint (audit: pass)\n  pnpm test:db (audit: could-not-run)\n") {
		t.Fatalf("import: %q %v", out, err)
	}
	if _, err := runIn("", "project", "adopt", "decide", "demo-app", "--accept-recommended"); err == nil || !strings.Contains(err.Error(), "gap(s) A1 are for the user") {
		t.Fatalf("accept with A1 undecided: %v", err)
	}
	if _, err := runIn("", "project", "adopt", "decide", "demo-app", "--project", "other", "--accept-recommended"); err == nil || !strings.Contains(err.Error(), "the name demo-app and --project other differ") {
		t.Errorf("name and --project differ: %v", err)
	}
	out, err = runIn("A1 move \"release/<date> branches, tagged\"\n", "project", "adopt", "decide", "--project", "demo-app", "--stdin", "--accept-recommended")
	if err != nil || !strings.Contains(out, "decided A1 move \"release/<date> branches, tagged\"\n") ||
		!strings.Contains(out, "accepted A2 move \"type(scope): subject [ABC-12]\" (recommended)\n") || strings.Contains(out, "undecided") {
		t.Fatalf("decide and accept: %q %v", out, err)
	}
	rec, err := project.Load(r.Store, "demo-app")
	if err != nil || len(rec.Adoption.Gaps) != 2 || rec.Adoption.Gaps[0].Value != "release/<date> branches, tagged" ||
		rec.Adoption.Gaps[1].Value != "type(scope): subject [ABC-12]" {
		t.Fatalf("record: %+v %v", rec.Adoption, err)
	}
	out, err = runCLI("project", "status", "demo-app")
	if err != nil || !strings.Contains(out, "adoption gaps: 2, all decided\n") {
		t.Errorf("status: %q %v", out, err)
	}

	// Without a path, adopt prints its help, and facts still reads a path.
	if out, err := runCLI("project", "adopt"); err != nil || !strings.Contains(out, "adopt <path> registers") || !strings.Contains(out, "decide") {
		t.Errorf("adopt alone: %q %v", out, err)
	}
	if out, err := runCLI("project", "adopt", "facts", dir); err != nil || !strings.Contains(out, "default branch: main") {
		t.Errorf("adopt facts: %q %v", out, err)
	}
}

// A gaps file in an audit runner's out folder is imported as that
// runner's latest report; a later report asks for a new import.
func TestProjectAdoptDecideImportsTheAuditsReport(t *testing.T) {
	r, dir := adoptRunner(t)
	t.Setenv("HRK_TASK", "")
	if _, err := adoptCmd(t, r, adoptRun{Path: dir, Name: "demo-app", Team: project.TeamSolo}); err != nil {
		t.Fatal(err)
	}
	tasks, _ := r.Store.List()
	audit := tasks[0]
	finished := audit.CreatedAt.Add(time.Minute)
	if _, err := r.Store.Update(audit.ID, func(x *task.Task) error { x.Status, x.FinishedAt = task.Done, finished; return nil }); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(r.OutDir(audit.ID), project.GapsFile)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("gaps: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _ := runCLI("project", "status", "demo-app"); !strings.Contains(out, "adoption audit: "+audit.ID+" is done") {
		t.Fatalf("status before the import:\n%s", out)
	}
	out, err := runIn("", "project", "adopt", "decide", "demo-app", "--import-gaps", file)
	if err != nil || !strings.Contains(out, "imported 0 adoption gap(s) into demo-app from the audit "+audit.ID+"\n") {
		t.Fatalf("import: %q %v", out, err)
	}
	rec, _ := project.Load(r.Store, "demo-app")
	if rec.Adoption.AuditTask != audit.ID || !rec.Adoption.AuditReport.Equal(finished) {
		t.Fatalf("adoption = %+v", rec.Adoption)
	}
	if out, _ := runCLI("project", "status", "demo-app"); strings.Contains(out, "adoption audit:") {
		t.Fatalf("status after the import:\n%s", out)
	}
	// A revision's later report is not imported yet.
	if _, err := r.Store.Update(audit.ID, func(x *task.Task) error { x.FinishedAt = finished.Add(time.Hour); return nil }); err != nil {
		t.Fatal(err)
	}
	if out, _ := runCLI("project", "status", "demo-app"); !strings.Contains(out, "adoption audit: "+audit.ID+" is done; its gaps are not imported yet") {
		t.Fatalf("status after a revision:\n%s", out)
	}
}
