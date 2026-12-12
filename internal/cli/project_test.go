package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

func runCLI(args ...string) (string, error) {
	root := NewRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	return out.String(), err
}

// TestProjectGuard lists every command that changes a project: each must
// refuse to run inside a runner before it touches any state.
func TestProjectGuard(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("HRK_STATE_DIR", stateDir)
	t.Setenv("HRK_TASK", "t1")
	for _, args := range [][]string{
		{"project", "register", t.TempDir()},
		{"project", "forget", "demo-app"},
		{"project", "forget", "demo-app", "--yes"},
		{"new", filepath.Join(t.TempDir(), "app"), "--stdin"},
		{"project", "run", "spec"},
		{"project", "run", "ux", "--project", "demo-app", "--stdin"},
		{"project", "share", "stitch", "on"},
		{"project", "share", "lavish-hosted", "off", "--project", "demo-app"},
		{"project", "run", "pack", "--docx"},
		{"project", "approve", "spec"},
		{"project", "approve", "spec", "--waive-pack", "--by", "Lan"},
		{"project", "approve", "pack", "--project", "demo-app"},
		{"project", "changes", "spec", "--stdin"},
		{"project", "changes", "pack", "--stdin", "--project", "demo-app"},
		{"project", "reject", "spec", "--note", "no"},
		{"project", "reject", "pack", "--note", "no", "--by", "Lan"},
		{"project", "decide", "--stdin"},
		{"project", "run", "change", "--stdin"},
		{"project", "cr", "decide", "1", "next"},
		{"project", "cr", "decide", "CR-2", "now", "--blocking", "--project", "demo-app"},
		{"project", "cr", "decide", "3", "reject", "--note", "no", "--by", "Lan"},
		{"project", "backlog", "add", "--stdin"},
		{"project", "dep", "add", "Payments sandbox", "--owner", "vendor"},
		{"project", "dep", "add", "Domain", "--owner", "user", "--secret-location", "registrar account", "--project", "demo-app"},
		{"project", "dep", "set", "D1", "--status", "ready"},
		{"project", "milestone", "start", "M0"},
		{"project", "milestone", "start", "M1", "--project", "demo-app", "--agent", "codex"},
		{"project", "milestone", "chain", "M1"},
		{"project", "milestone", "chain", "M2", "--project", "demo-app", "--language", "vi"},
		{"project", "milestone", "done", "M1"},
		{"project", "milestone", "done", "M2", "--project", "demo-app", "--merged-commit", "3f9c2ab"},
		{"project", "milestone", "reopen", "M1", "--reason", "export drops a row"},
		{"project", "milestone", "reopen", "M1", "--project", "demo-app"},
		{"project", "milestone", "close", "M1"},
		{"project", "milestone", "add", "M8", "--title", "New milestone", "--after", "M7"},
		{"project", "milestone", "move", "M5", "--after", "M8"},
		{"project", "milestone", "patch", "M6", "--tag", "v0.6.1"},
		{"project", "milestone", "close", "M1", "--project", "demo-app", "--agent", "codex"},
		{"project", "run", "graduate"},
		{"project", "graduate"},
		{"project", "process", "set", "jira.key=ABC"},
		{"project", "process", "set", "--project", "demo-app", "dod=tests pass"},
		{"project", "team", "small"},
		{"project", "team", "large", "--project", "demo-app"},
		{"project", "adopt", "finish"},
		{"project", "adopt", "apply", "--dry-run"},
		{"project", "adopt", "apply", "demo-app"},
		{"project", "adopt", t.TempDir(), "--team", "small"},
		{"project", "adopt", "decide", "--import-gaps", "gaps.yaml"},
		{"project", "adopt", "decide", "demo-app", "--stdin"},
		{"project", "adopt", "decide", "--accept-recommended"},
		{"project", "request", "GCD-1", "--stdin"},
		{"project", "request", "GCD-2", "--brief", "brief.md", "--project", "demo-app"},
		{"project", "request", "set", "GCD-1", "ready"},
		{"project", "initiative", "pack", "GCD-19"},
		{"project", "initiative", "run", "ai-agent"},
		{"project", "initiative", "run", "ai-agent", "--dry-run"},
		{"project", "initiative", "close", "ai-agent"},
		{"project", "initiative", "pack", "GCD-19", "--slug", "ai-agent", "--stdin", "--project", "demo-app"},
		{"project", "initiative", "approve", "ai-agent", "--by", "Sun"},
		{"project", "initiative", "changes", "ai-agent", "--by", "Sun", "--stdin"},
		{"project", "initiative", "reject", "ai-agent", "--by", "Sun", "--note", "no", "--project", "demo-app"},
		{"project", "adopt", "finish", "demo-app"},
		{"project", "graduate", "--project", "demo-app", "--export", t.TempDir(), "--include-original", "--yes"},
	} {
		if _, err := runCLI(args...); !errors.Is(err, project.ErrInsideRunner) {
			t.Errorf("%v inside a runner: err = %v", args, err)
		}
	}
	if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
		t.Errorf("a refused command touched state: %v", err)
	}
}

func TestProjectRegisterAndForget(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("HRK_STATE_DIR", stateDir)
	t.Setenv("HRK_TASK", "")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	out, err := runCLI("project", "register", dir, "--name", "demo-app")
	if err != nil || out != "registered demo-app at "+dir+" (unknown, standard track); its runners report to project:demo-app\n"+
		"to get its news in this session, run hrk main --project demo-app\n"+
		"process: team size not set (required); list it with: hrk project check demo-app\n" {
		t.Fatalf("register: %q %v", out, err)
	}
	// Registering attaches nothing; the line above says how.
	s, err := state.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	cwd, _ := os.Getwd()
	if got := s.MainProjects(runner.CallerOwner(context.Background(), cwd)); len(got) != 0 {
		t.Fatalf("attached = %q", got)
	}
	if _, err := runCLI("project", "register", dir, "--name", "again"); err == nil {
		t.Fatal("registered the same folder twice")
	}
	if out, err := runCLI("project", "forget", "demo-app"); err != nil || !strings.HasPrefix(out, "forgot demo-app") {
		t.Fatalf("forget: %q %v", out, err)
	}
	if _, err := runCLI("project", "forget", "demo-app"); err == nil {
		t.Fatal("forgot an unknown project")
	}
}

func TestNewProjectFromStdin(t *testing.T) {
	t.Setenv("HRK_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	t.Setenv("HRK_TASK", "")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@t")
	// herdr is down: the project is still created, with a warning.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "herdr"), []byte("#!/bin/sh\necho 'herdr is not running' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "demo-app")

	root := NewRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader("A small tool that tracks reading lists.\n"))
	root.SetArgs([]string{"new", path, "--stdin", "--remote", "git@example.com:team/demo-app.git"})
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("new: %v\n%s", err, out.String())
	}
	got := out.String()
	for _, want := range []string{
		"created demo-app at " + path + " (commit ",
		", branch main)\n",
		"remote: origin git@example.com:team/demo-app.git\n",
		"workspace: not created: ",
		"brief: original kept untracked at " + filepath.Join(path, project.BriefDir, project.IdeaFile) + "\n",
		"to get its news in this session, run hrk main --project demo-app\n",
		"next: hrk project status demo-app\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	if _, err := runCLI("new", filepath.Join(dir, "other")); err == nil || !strings.Contains(err.Error(), "--brief FILE or --stdin") {
		t.Errorf("new without a brief: %v", err)
	}
}

func TestAutoarmWakesForProjectNews(t *testing.T) {
	r := testRunner(t)
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Store.ReserveProject("demo-app", repo); err != nil {
		t.Fatal(err)
	}
	if err := r.Store.CommitProject("demo-app"); err != nil {
		t.Fatal(err)
	}
	newTask := func(pane string) *task.Task {
		tk := &task.Task{
			Kind: "fix", Agent: "claude", Prompt: "x", Title: "write spec", Owner: task.ProjectOwner("demo-app"),
			Project: "demo-app", Gate: task.GateAuto, Status: task.Running,
		}
		tk.Herdr.PaneID = pane
		if err := r.Store.Create(tk); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	var stderr strings.Builder
	// A main session in another folder, with nothing attached, has none of
	// the project's news: with no task of its own the hook leaves at once,
	// and with one running it waits and is not woken.
	newTask("w1:p1")
	// Cancelled after a while, so a hook that waits after all fails instead
	// of hanging; a deadline would read as wait's timeout and re-arm.
	quick, cancelQuick := context.WithCancel(context.Background())
	defer time.AfterFunc(2*time.Second, cancelQuick).Stop()
	if reason := autoarm(quick, r, "/main", &stderr); reason != "no-news" || stderr.Len() != 0 || quick.Err() != nil {
		t.Fatalf("unattached folder: reason %s, %q", reason, stderr.String())
	}
	mainTask := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: "fix login", Owner: "/main", Gate: task.GateAuto, Status: task.Running}
	mainTask.Herdr.PaneID = "w1:p0"
	if err := r.Store.Create(mainTask); err != nil {
		t.Fatal(err)
	}
	unattached := newTask("w1:p3")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		_, _ = r.Report(unattached.ID, runner.ReportOptions{Status: task.Done, Summary: "Spec written"})
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	if reason := autoarm(ctx, r, "/main", &stderr); reason != "interrupted" || stderr.Len() != 0 {
		t.Fatalf("unattached folder with a running task: reason %s, %q", reason, stderr.String())
	}
	// One in the project's repository has it, and so does one the project
	// is attached to.
	if err := r.Store.SetMainProjects("/main", []string{"demo-app"}); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{filepath.Join(repo, "sub"), "/main"} {
		tk := newTask("w1:p2")
		go func() {
			time.Sleep(100 * time.Millisecond)
			_, _ = r.Report(tk.ID, runner.ReportOptions{Status: task.Done, Summary: "Spec written"})
		}()
		stderr.Reset()
		if reason := autoarm(context.Background(), r, owner, &stderr); reason != "wake-requested" ||
			!strings.Contains(stderr.String(), tk.ID+" done · write spec") {
			t.Fatalf("%s: reason %s, %q", owner, reason, stderr.String())
		}
	}
}

func TestMainAttachesProjects(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("HRK_STATE_DIR", stateDir)
	t.Setenv("HRK_TASK", "")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	kit, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(kit)
	s, err := state.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"demo-app": repo, "other-app": filepath.Join(kit, "other")} {
		if _, err := s.ReserveProject(name, path); err != nil {
			t.Fatal(err)
		}
		if err := s.CommitProject(name); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := runCLI("main"); err != nil || strings.Contains(out, "attached projects") {
		t.Fatalf("nothing attached: %q %v", out, err)
	}
	if out, err := runCLI("main", "--project", "other-app"); err != nil || !strings.Contains(out, "attached projects: other-app (") {
		t.Fatalf("attach: %q %v", out, err)
	}
	// By path, replacing what an earlier hrk main attached; a later hrk main
	// without --project keeps it.
	if _, err := runCLI("main", "--project", filepath.Join(repo, "docs")); err != nil {
		t.Fatal(err)
	}
	if out, err := runCLI("main"); err != nil || !strings.Contains(out, "attached projects: demo-app (") {
		t.Fatalf("resume: %q %v", out, err)
	}
	if got := s.MainProjects(kit); !slices.Equal(got, []string{"demo-app"}) {
		t.Fatalf("attached = %q", got)
	}
	for _, v := range []string{"nope", t.TempDir()} {
		_, err := runCLI("main", "--project", v)
		if err == nil || !strings.Contains(err.Error(), "unknown project") ||
			!strings.Contains(err.Error(), "demo-app") || !strings.Contains(err.Error(), repo) || !strings.Contains(err.Error(), "other-app") {
			t.Fatalf("%s: %v", v, err)
		}
	}
	if _, err := runCLI("wait", "--project", "nope", "--timeout", "1ms"); err == nil || !strings.Contains(err.Error(), repo) {
		t.Fatalf("wait: %v", err)
	}
	if got := s.MainProjects(kit); !slices.Equal(got, []string{"demo-app"}) {
		t.Fatalf("a refused --project changed the attached projects: %q", got)
	}
	if out, err := runCLI("main", "--no-projects"); err != nil || !strings.Contains(out, "attached projects: none (") || len(s.MainProjects(kit)) != 0 {
		t.Fatalf("clear: %q %v %q", out, err, s.MainProjects(kit))
	}
	if _, err := runCLI("main", "--no-projects", "--project", "demo-app"); err == nil {
		t.Fatal("--no-projects with --project was accepted")
	}
}

func TestAutoarmWakesForAProjectStartedAfterIt(t *testing.T) {
	r := testRunner(t)
	mainTask := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: "fix login", Owner: "/main", Gate: task.GateAuto, Status: task.Running}
	mainTask.Herdr.PaneID = "w1:p1"
	if err := r.Store.Create(mainTask); err != nil {
		t.Fatal(err)
	}
	type armed struct {
		reason string
		stderr string
	}
	ch := make(chan armed, 1)
	go func() {
		var stderr strings.Builder
		reason := autoarm(context.Background(), r, "/main", &stderr)
		ch <- armed{reason, stderr.String()}
	}()
	time.Sleep(100 * time.Millisecond)
	// new registers a project and attaches it while the hook waits; its
	// runner reports.
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Store.ReserveProject("demo-app", repo); err != nil {
		t.Fatal(err)
	}
	if err := r.Store.CommitProject("demo-app"); err != nil {
		t.Fatal(err)
	}
	if err := r.Store.SetMainProjects("/main", []string{"demo-app"}); err != nil {
		t.Fatal(err)
	}
	tk := &task.Task{
		Kind: "fix", Agent: "claude", Prompt: "x", Title: "write spec", Owner: task.ProjectOwner("demo-app"),
		Project: "demo-app", Gate: task.GateAuto, Status: task.Running,
	}
	tk.Herdr.PaneID = "w1:p2"
	if err := r.Store.Create(tk); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Report(tk.ID, runner.ReportOptions{Status: task.Done, Summary: "Spec written"}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-ch:
		if got.reason != "wake-requested" || !strings.Contains(got.stderr, tk.ID+" done · write spec") {
			t.Fatalf("reason %s, %q", got.reason, got.stderr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the project's news never reached the hook")
	}
}

func TestBrokenRegistryKeepsOtherCommandsWorking(t *testing.T) {
	r := testRunner(t)
	if err := os.WriteFile(filepath.Join(r.Store.Dir(), "projects.json"), []byte(`{"schemaVersion": 99, "projects": []}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.Store.SetMainProjects("/main", []string{"demo-app"}); err != nil {
		t.Fatal(err)
	}
	tk := &task.Task{
		Kind: "fix", Agent: "claude", Prompt: "x", Title: "write spec", Owner: task.ProjectOwner("demo-app"),
		Project: "demo-app", Gate: task.GateAuto, Status: task.Running,
	}
	tk.Herdr.PaneID = "w1:p1"
	if err := r.Store.Create(tk); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		_, _ = r.Report(tk.ID, runner.ReportOptions{Status: task.Done, Summary: "Spec written"})
	}()
	var stderr strings.Builder
	if reason := autoarm(context.Background(), r, "/main", &stderr); reason != "wake-requested" ||
		!strings.Contains(stderr.String(), tk.ID+" done") {
		t.Fatalf("reason %s, %q", reason, stderr.String())
	}
	if line, err := r.RouteTelegram(context.Background(), "status demo-app"); err != nil || !strings.HasPrefix(line, "ambiguous: no task is waiting") {
		t.Fatalf("telegram routing: %q %v", line, err)
	}
}

func TestProjectStatus(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("HRK_STATE_DIR", stateDir)
	t.Setenv("HRK_TASK", "")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// herdr is down: status never asks it.
	t.Setenv("PATH", t.TempDir()+string(os.PathListSeparator)+os.Getenv("PATH"))
	elsewhere, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(elsewhere)

	if out, err := runCLI("project", "status"); err != nil || !strings.HasPrefix(out, "no project is registered") {
		t.Fatalf("no projects: %q %v", out, err)
	}
	repos := map[string]string{}
	for _, name := range []string{"demo-app", "demo-cli"} {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://user:secret@example.com/team/" + name + ".git"}} {
			if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
		if _, err := runCLI("project", "register", dir, "--name", name); err != nil {
			t.Fatal(err)
		}
		repos[name] = dir
	}
	store, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range []*task.Task{
		{
			Kind: "research", Agent: "claude", Prompt: "x", Title: "read brief", Owner: task.ProjectOwner("demo-app"),
			Project: "demo-app", Stage: "intake", Gate: task.GateAuto, Status: task.Running,
		},
		{
			Kind: "research", Agent: "claude", Prompt: "x", Title: "other", Owner: task.ProjectOwner("demo-cli"),
			Project: "demo-cli", Stage: "spec", Gate: task.GateAuto, Status: task.NeedsHuman, Question: "Which?",
		},
	} {
		if err := store.Create(tk); err != nil {
			t.Fatal(err)
		}
	}

	// Two projects and a folder outside both: one line per project.
	out, err := runCLI("project", "status")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "NAME") ||
		strings.Join(strings.Fields(lines[1]), " ") != "demo-app "+repos["demo-app"]+" intake none yet 1" ||
		strings.Join(strings.Fields(lines[2]), " ") != "demo-cli "+repos["demo-cli"]+" spec none yet 1" {
		t.Fatalf("list:\n%s", out)
	}

	// Inside a project, its status; the remote shows no credentials.
	t.Chdir(repos["demo-app"])
	out, err = runCLI("project", "status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"demo-app · unknown/standard · " + repos["demo-app"] + "\n",
		"remote: https://example.com/team/demo-app.git\n",
		"stage: intake\n",
		"runners:\n  t1 running · stage intake · read brief\n",
		"waiting on you: none\n",
		"next: wait for the 1 runner(s) at work",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "secret") || strings.Contains(out, "demo-cli") || strings.Contains(out, "t2") {
		t.Errorf("status shows another project or a credential:\n%s", out)
	}

	// A lost record prints the fix.
	if err := os.Remove(filepath.Join(store.ProjectDir("demo-cli"), "record.json")); err != nil {
		t.Fatal(err)
	}
	out, err = runCLI("project", "status", "demo-cli")
	if err != nil || !strings.Contains(out, "record: missing\n") ||
		!strings.Contains(out, "hrk project register "+repos["demo-cli"]+" --name demo-cli") {
		t.Errorf("missing record: %q %v", out, err)
	}
	if _, err := runCLI("project", "status", "nope"); err == nil {
		t.Error("status of an unknown project")
	}
	if _, err := runCLI("events", "--project", "demo-app"); err == nil || !strings.Contains(err.Error(), "--learning") {
		t.Errorf("events --project without --learning: %v", err)
	}
}
