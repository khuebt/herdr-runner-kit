package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/project"
)

// processFor renders a process standard recording the example of every
// value item of team's checklist, but the keys in skip.
func processFor(team string, skip []string) string {
	values := map[string]string{}
	for _, it := range project.Checklist {
		if it.Kind == project.KindValue && it.Level(team) != "" && !slices.Contains(skip, it.Key) {
			values[it.Key] = it.Example
		}
	}
	data, err := project.RenderProcess(values)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// processArgs returns key=value arguments for every value item of team's
// checklist, but the keys in skip.
func processArgs(team string, skip ...string) []string {
	var args []string
	for _, it := range project.Checklist {
		if it.Kind == project.KindValue && it.Level(team) != "" && !slices.Contains(skip, it.Key) {
			args = append(args, it.Key+"="+it.Example)
		}
	}
	return args
}

func TestProjectCheckProcessSetAndTeam(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("HRK_STATE_DIR", stateDir)
	t.Setenv("HRK_TASK", "")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@t")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if _, err := runCLI("project", "register", dir, "--name", "demo-app", "--team", "medium"); err == nil || !strings.Contains(err.Error(), `team "medium"`) {
		t.Fatalf("register with a bad team: %v", err)
	}
	out, err := runCLI("project", "register", dir, "--name", "demo-app", "--team", "small")
	if err != nil || !strings.Contains(out, "process: small team: 13 required and 3 recommended item(s) missing; M0 writes 11 file(s); list it with: hrk project check demo-app\n") {
		t.Fatalf("register: %q %v", out, err)
	}

	out, err = runCLI("project", "check", "demo-app")
	if err == nil || !strings.Contains(err.Error(), "misses 13 required item(s)") {
		t.Fatalf("check with missing items: %v", err)
	}
	for _, want := range []string{
		"process of demo-app: small team: 13 required and 3 recommended item(s) missing",
		"  required    jira.key: Jira project key, such as \"ABC\"\n",
		"  recommended hooks:",
		"  M0 writes   files.pr-template:",
		"record: hrk project process set --project demo-app key=value ...\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("check lacks %q:\n%s", want, out)
		}
	}

	out, err = runCLI(append([]string{"project", "process", "set", "--project", "demo-app"}, processArgs(project.TeamSmall, "hooks", "release.process")...)...)
	if err != nil || !strings.Contains(out, "recorded 14 value(s) in "+project.ProcessPath+"; committed in ") ||
		!strings.Contains(out, "process of demo-app: small team: 0 required and 2 recommended item(s) missing") {
		t.Fatalf("process set: %q %v", out, err)
	}
	if out, err := runCLI("project", "check", "demo-app"); err != nil || strings.Contains(out, "required    ") {
		t.Fatalf("check with only a recommended item missing: %q %v", out, err)
	}
	if _, err := runCLI("project", "process", "set", "--project", "demo-app", "jira.board=https://lan:fake-secret-1234@example.atlassian.net/b"); err == nil ||
		strings.Contains(err.Error(), "fake-secret") {
		t.Fatalf("a secret was taken or echoed: %v", err)
	}

	// A milestone's epic key is taken as a ticket key, and anything else is refused.
	out, err = runCLI("project", "process", "set", "--project", "demo-app", "jira.epic.M0=ABC-40", "jira.epic.M12=ABC-52")
	if err != nil || !strings.Contains(out, "recorded 2 value(s) in "+project.ProcessPath+"; committed in ") {
		t.Fatalf("set epic keys: %q %v", out, err)
	}
	if got, err := exec.Command("git", "-C", dir, "show", "HEAD:"+project.ProcessPath).Output(); err != nil ||
		!strings.Contains(string(got), "jira.epic.M0: ABC-40") || !strings.Contains(string(got), "jira.epic.M12: ABC-52") {
		t.Fatalf("committed standard lacks the epic keys: %v\n%s", err, got)
	}
	for _, arg := range []string{"jira.epic.M0=ABC", "jira.epic.M0=todo", "jira.epic.X=ABC-1", "jira.ticket.discovery=ABC-12 (draft)"} {
		if _, err := runCLI("project", "process", "set", "--project", "demo-app", arg); err == nil {
			t.Errorf("process set took %q", arg)
		}
	}

	out, err = runCLI("project", "team", "large", "--project", "demo-app")
	if err != nil || !strings.Contains(out, "demo-app has team size large") || !strings.Contains(out, "large team: 2 required and 1 recommended item(s) missing") {
		t.Fatalf("team: %q %v", out, err)
	}
	out, err = runCLI("project", "status", "demo-app")
	if err != nil || !strings.Contains(out, "process: large team: 2 required and 1 recommended item(s) missing") ||
		!strings.Contains(out, "  required    release.process:") {
		t.Fatalf("status: %q %v", out, err)
	}

	head := func() string {
		out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	before := head()
	out, err = runCLI("project", "handbook", "apply", "demo-app", "--dry-run")
	if err != nil || !strings.Contains(out, "add    handbook/foundation/architecture.md\n") || !strings.Contains(out, "add    handbook/runbooks/incident.md\n") ||
		!strings.Contains(out, "dry run: would change 14 file(s) and record that the project adopted the layout; nothing was changed\n") || head() != before {
		t.Fatalf("handbook apply --dry-run: %q %v", out, err)
	}
	out, err = runCLI("project", "handbook", "apply", "demo-app")
	if err != nil || !strings.Contains(out, "changed 14 file(s); committed in ") || !strings.Contains(out, "demo-app adopted the handbook layout") || head() == before {
		t.Fatalf("handbook apply: %q %v", out, err)
	}
	before = head()
	out, err = runCLI("project", "handbook", "apply", "demo-app")
	if err != nil || !strings.Contains(out, "keep   handbook/foundation/architecture.md\n") || !strings.Contains(out, "no file to change\n") ||
		strings.Contains(out, "adopted") || head() != before {
		t.Fatalf("handbook apply again: %q %v", out, err)
	}
	out, err = runCLI("project", "handbook", "apply", "demo-app", "--dry-run")
	if err != nil || !strings.Contains(out, "dry run: demo-app follows the handbook layout; nothing would change\n") {
		t.Fatalf("handbook apply --dry-run when complete: %q %v", out, err)
	}

	brief := filepath.Join(t.TempDir(), "brief.md")
	if err := os.WriteFile(brief, []byte("# idea\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI("new", filepath.Join(t.TempDir(), "app"), "--brief", brief, "--team", "medium"); err == nil || !strings.Contains(err.Error(), `team "medium"`) {
		t.Errorf("new with a bad team: %v", err)
	}
}
