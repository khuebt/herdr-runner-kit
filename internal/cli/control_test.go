package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/config"
	"github.com/khuebt/herdr-runner-kit/internal/herdr"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

func TestPromptTextRefusesTooLong(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(strings.Repeat("x", maxPromptBytes-1) + "\n"))
	if got, err := promptText(cmd, nil, true); err != nil || len(got) != maxPromptBytes-1 {
		t.Fatalf("at the limit: %d bytes, %v", len(got), err)
	}
	cmd.SetIn(strings.NewReader(strings.Repeat("x", maxPromptBytes+1)))
	if _, err := promptText(cmd, nil, true); err == nil {
		t.Fatal("over the limit: no error")
	}
}

func TestTabState(t *testing.T) {
	now := time.Date(2026, 10, 13, 16, 0, 0, 0, time.Local)
	open := task.Herdr{PaneID: "w1:p1"}
	for _, c := range []struct {
		t    task.Task
		want string
	}{
		{task.Task{Status: task.Queued}, "-"},
		{task.Task{Status: task.Running, Herdr: open}, "open"},
		{task.Task{Status: task.Done, FinishedAt: now.Add(-15 * time.Minute), Herdr: open}, "open, closes 16:15"},
		{task.Task{Status: task.Done, FinishedAt: now.Add(-time.Hour), Herdr: open}, "open, due"},
		{task.Task{Status: task.Done, FinishedAt: now.Add(-time.Hour), Herdr: open, Keep: true}, "kept"},
		{task.Task{Status: task.Done, Herdr: task.Herdr{PaneID: "w1:p1", Closed: true}}, "closed"},
		{task.Task{Status: task.Done, Herdr: task.Herdr{PaneID: "w1:p1", Closed: true}, Worktree: &task.Worktree{}}, "closed, worktree kept"},
		{task.Task{Status: task.Done, Herdr: task.Herdr{PaneID: "w1:p1", Closed: true}, Worktree: &task.Worktree{Removed: true}}, "closed"},
	} {
		if got := tabState(&c.t, now, 0); got != c.want {
			t.Errorf("tabState(%s) = %q, want %q", c.t.Status, got, c.want)
		}
	}
	kept := task.Task{Status: task.Done, FinishedAt: now.Add(-time.Hour), Herdr: open, Keep: true}
	if got := tabState(&kept, now, 4*time.Hour); got != "kept until 19:00" {
		t.Errorf("kept with a lifetime: %q", got)
	}
}

func TestKeepLine(t *testing.T) {
	now := time.Date(2026, 10, 13, 16, 0, 0, 0, time.Local)
	tk := task.Task{ID: "t3", Status: task.Done, FinishedAt: now.Add(-15 * time.Minute), Herdr: task.Herdr{PaneID: "w1:p1"}}
	if got := keepLine(&tk, now, 0); got != "t3 closes on its own at 16:15" {
		t.Errorf("off: %q", got)
	}
	tk.Keep = true
	if got := keepLine(&tk, now, 0); got != "t3 kept open; close it with stop t3" {
		t.Errorf("on: %q", got)
	}
	if got := keepLine(&tk, now, 4*time.Hour); got != "t3 kept open until 19:45; close it sooner with stop t3" {
		t.Errorf("on with a lifetime: %q", got)
	}
	running := task.Task{ID: "t4", Status: task.Running, Keep: true, Herdr: task.Herdr{PaneID: "w1:p2"}}
	if got := keepLine(&running, now, 90*time.Minute); got != "t4 kept open for 1h30m after it finishes; close it sooner with stop t4" {
		t.Errorf("running with a lifetime: %q", got)
	}
	tk.Keep, tk.Herdr.Closed = false, true
	if got := keepLine(&tk, now, 0); got != "t3 closed now" {
		t.Errorf("closed: %q", got)
	}
}

func TestSpawnLineNamesTheBase(t *testing.T) {
	tk := &task.Task{
		ID: "t1", Status: task.Starting, Agent: "claude", Kind: "fix", Title: "fix login",
		Worktree: &task.Worktree{Branch: "fix/x", Base: "main"},
	}
	if got, want := spawnLine(tk), "t1 starting · claude · fix · worktree fix/x from main · fix login"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	tk.Worktree.Base = "HEAD" // no default branch, as on a detached HEAD
	if got, want := spawnLine(tk), "t1 starting · claude · fix · worktree fix/x from HEAD · fix login"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	// A queued child takes its base from its parent once that is done.
	tk.Status, tk.After, tk.Worktree.Base = task.Queued, []string{"t0"}, ""
	if got, want := spawnLine(tk), "t1 queued · claude · fix · worktree fix/x · after t0 · fix login"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSpawnLineNamesAnotherOwner(t *testing.T) {
	dir := t.TempDir()
	tk := &task.Task{ID: "t1", Status: task.Starting, Agent: "claude", Kind: "research", Title: "x", Cwd: dir, Owner: dir}
	if got := otherOwner(context.Background(), tk, ""); got != "" {
		t.Errorf("the folder's own owner shown: %q", got)
	}
	tk.Owner = "/repo"
	if got, want := ownedSpawnLine(tk, otherOwner(context.Background(), tk, "")), "t1 starting · claude · research · reports to /repo · x"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	tk.Project, tk.Owner = "shop", task.ProjectOwner("shop")
	if got := otherOwner(context.Background(), tk, ""); got != "" {
		t.Errorf("a project task's own owner shown: %q", got)
	}
	// A labelled main's spawn in its own repository reports to it, unnamed;
	// another label, or the label from another folder, is named.
	tk.Project, tk.Owner = "", task.LabelOwner(dir, "review")
	if got := otherOwner(context.Background(), tk, tk.Owner); got != "" {
		t.Errorf("the calling labelled main shown: %q", got)
	}
	if got := otherOwner(context.Background(), tk, task.LabelOwner(dir, "other")); got != tk.Owner {
		t.Errorf("another label = %q, want it named", got)
	}
	tk.Project = "shop" // a project task of the labelled main's own repository
	if got := otherOwner(context.Background(), tk, tk.Owner); got != "" {
		t.Errorf("the calling labelled main shown for its project task: %q", got)
	}
	tk.Project = ""
	tk.Cwd = t.TempDir()
	if got := otherOwner(context.Background(), tk, tk.Owner); got != tk.Owner {
		t.Errorf("a spawn from a scratchpad = %q, want the labelled owner named", got)
	}
}

func TestBranchNote(t *testing.T) {
	got := branchNote("hrk/t1-x", []string{"feat/CSD-1-a", "main"})
	want := "note: branch hrk/t1-x is the kit's default; recent branches here: feat/CSD-1-a, main. " +
		"Pass --branch to follow the repository's convention."
	if got != want {
		t.Errorf("note = %q", got)
	}
	if got := branchNote("t1-x", nil); got != "note: branch t1-x is the kit's default." {
		t.Errorf("note without branches = %q", got)
	}
}

func TestStopManyIDs(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("HRK_STATE_DIR", stateDir)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HRK_TASK", "")
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	for _, f := range []string{"half-done.go", "plans/notes.md"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, f), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store, err := state.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.Create(&task.Task{Status: task.Running, Owner: "/o", Cwd: repo, RepoRoot: repo}); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runCLI("stop", "t1", "t2", "bad")
	if err == nil || !strings.Contains(err.Error(), "could not stop bad") {
		t.Fatalf("stop with a bad id: %v", err)
	}
	if !strings.Contains(out, "t1 stopped\n") || !strings.Contains(out, "t2 stopped\n") {
		t.Errorf("output:\n%s", out)
	}
	if want := "note: 1 untracked files in " + repo + ", which the runner may have left: half-done.go\n"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
	for _, id := range []string{"t1", "t2"} {
		if got, err := store.Get(id); err != nil || got.Status != task.Stopped {
			t.Errorf("%s = %+v, %v", id, got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, "half-done.go")); err != nil {
		t.Errorf("stop deleted the runner's file: %v", err)
	}
	if _, err := runCLI("stop", "t9"); err == nil || strings.Contains(err.Error(), "could not stop") {
		t.Errorf("one bad id: %v", err)
	}
}

// TestGCOwners closes only the finished runners of the selected owners:
// by default this main session's and the projects', never another main
// session's.
func TestGCOwners(t *testing.T) {
	for _, tc := range []struct {
		name   string
		owners runner.Owners
		want   []string
	}{
		{"default", runner.Owners{Owner: "/a", Projects: true}, []string{"t1", "t3"}},
		{"owner", runner.Owners{Owner: "/b"}, []string{"t2"}},
		{"all", runner.Owners{}, []string{"t1", "t2", "t3"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := state.Open(filepath.Join(t.TempDir(), "state"))
			if err != nil {
				t.Fatal(err)
			}
			done := time.Now().Add(-time.Hour)
			for i, owner := range []string{"/a", "/b", "project:web"} {
				tk := &task.Task{
					Owner: owner, Status: task.Done, FinishedAt: done,
					Herdr: task.Herdr{TabID: "tab" + strconv.Itoa(i), PaneID: "pane" + strconv.Itoa(i)},
				}
				if err := store.Create(tk); err != nil {
					t.Fatal(err)
				}
			}
			r := runner.New(store, config.Default(), "/usr/local/bin/hrk")
			r.Herdr = &herdr.Client{Bin: "herdr", Exec: (&fakeHerdrExec{}).exec}
			r.ProcTable = nil
			r.Notify = nil
			closed, err := r.GC(context.Background(), tc.owners, 0, false, false)
			slices.Sort(closed)
			if err != nil || !slices.Equal(closed, tc.want) {
				t.Errorf("closed = %v, %v; want %v", closed, err, tc.want)
			}
		})
	}
}

func TestGCOwnerAndAllExcludeEachOther(t *testing.T) {
	cmd := newGCCommand()
	cmd.SetArgs([]string{"--owner", "/a", "--all"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "[all owner] were all set") {
		t.Errorf("err = %v", err)
	}
}

func TestStopWarnsOfDependents(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("HRK_STATE_DIR", stateDir)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HRK_TASK", "")
	store, err := state.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range []*task.Task{
		{Status: task.Running, Owner: "/o"},
		{Status: task.Queued, Owner: "/o", Title: "second", After: []string{"t1"}},
		{Status: task.Held, Owner: "/o", Title: "third", After: []string{"t2"}},
		{Status: task.Running, Owner: "/o"},
	} {
		if err := store.Create(tk); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runCLI("stop", "t1", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	want := "warning: stopping t1 would fail 2 queued or held task(s):\n  t2 second (parent t1 stopped)\n  t3 third (parent t2 failed)\n"
	if out != want {
		t.Errorf("dry run:\n%s\nwant\n%s", out, want)
	}
	for id, status := range map[string]task.Status{"t1": task.Running, "t2": task.Queued, "t3": task.Held} {
		if got, _ := store.Get(id); got.Status != status {
			t.Errorf("dry run changed %s to %s", id, got.Status)
		}
	}
	if out, err := runCLI("stop", "t4", "--dry-run"); err != nil || out != "stopping fails no queued or held task\n" {
		t.Errorf("dry run of a childless task: %v %q", err, out)
	}
	out, err = runCLI("stop", "t1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, strings.Replace(want, "would", "will", 1)+"t1 stopped\n") {
		t.Errorf("stop:\n%s", out)
	}
	for id, status := range map[string]task.Status{"t1": task.Stopped, "t2": task.Failed, "t3": task.Failed} {
		if got, _ := store.Get(id); got.Status != status {
			t.Errorf("%s = %s, want %s", id, got.Status, status)
		}
	}
	if got, _ := store.Get("t2"); got.Error != "parent t1 stopped" {
		t.Errorf("t2 error %q", got.Error)
	}
}

// TestDefaultOwnersOfLabelledMains: from a shell, list, cleanup and gc take
// the folder's repository with every labelled main of it; from a labelled
// main, its own tasks and its attached projects'; --owner stays exact.
func TestDefaultOwnersOfLabelledMains(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	for key, value := range map[string]string{
		"HRK_STATE_DIR": stateDir, "XDG_CONFIG_HOME": t.TempDir(), "HRK_TASK": "", "HRK_MAIN": "",
		runner.MainOwnerEnv: "", runner.MainSessionIDEnv: "", "CLAUDE_CODE_SESSION_ID": "", mainNewsHarnessEnv: "",
	} {
		t.Setenv(key, value)
	}
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	store, err := state.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	a := task.LabelOwner(repo, "a")
	titles := map[string]string{
		repo: "plain-main", a: "label-a", task.LabelOwner(repo, "b"): "label-b",
		"/other": "other-main", "/other#a": "other-label", "project:web": "web-project", "project:shop": "shop-project",
	}
	for owner, title := range titles {
		if err := store.Create(&task.Task{Owner: owner, Title: title, Status: task.Done}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetMainProjects(a, []string{"shop"}); err != nil {
		t.Fatal(err)
	}
	list := func(want []string, args ...string) {
		t.Helper()
		out, err := runCLI(append([]string{"list"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		for _, title := range titles {
			if strings.Contains(out, title) != slices.Contains(want, title) {
				t.Errorf("list %q: %s shown = %v in\n%s", args, title, !slices.Contains(want, title), out)
			}
		}
	}
	list([]string{"plain-main", "label-a", "label-b", "web-project", "shop-project"})
	list([]string{"label-b"}, "--owner", task.LabelOwner(repo, "b"))
	all := make([]string, 0, len(titles))
	for _, title := range titles {
		all = append(all, title)
	}
	list(all, "--all", "--owner", task.LabelOwner(repo, "b")) // --all wins, as before
	shell := &cobra.Command{}
	shell.SetContext(context.Background())
	if owners := defaultOwners(shell); !owners.Labels || !owners.Has(a) || owners.Has("/other#a") {
		t.Errorf("shell owners = %+v", owners)
	}
	t.Setenv("HRK_MAIN", strconv.Itoa(os.Getpid()))
	t.Setenv(runner.MainOwnerEnv, a)
	list([]string{"label-a", "shop-project"})
	t.Setenv(runner.MainOwnerEnv, repo)
	list([]string{"plain-main", "web-project", "shop-project"})
}

// gc and cleanup without --owner take the default owners list does: from a
// plain shell the repository's mains, labelled ones included, and every
// project; inside a labelled main its own and its attached projects'.
func TestGCAndCleanupDefaultToTheMainsOwners(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	bin := t.TempDir()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git:", err)
	}
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"HRK_STATE_DIR": stateDir, "XDG_CONFIG_HOME": t.TempDir(), "HRK_TASK": "", "HRK_MAIN": "",
		runner.MainOwnerEnv: "", runner.MainSessionIDEnv: "", "CLAUDE_CODE_SESSION_ID": "", mainNewsHarnessEnv: "",
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1", "PATH": bin,
	} {
		t.Setenv(key, value)
	}
	// A herdr that fails, so gc names every runner it tries to close and
	// never reaches a real one.
	if err := os.WriteFile(filepath.Join(bin, "herdr"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	store, err := state.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	a := task.LabelOwner(repo, "a")
	ids := map[string]string{}
	for _, owner := range []string{repo, a, task.LabelOwner(repo, "b"), "/other", task.ProjectOwner("web"), task.ProjectOwner("shop")} {
		tk := &task.Task{
			Kind: "code", Agent: "codex", Prompt: "x", Owner: owner, Gate: task.GateAuto, Status: task.Done,
			UseWorktree: true, Worktree: &task.Worktree{Path: t.TempDir(), Branch: "feat/x"}, FinishedAt: time.Now().Add(-time.Hour),
		}
		tk.Herdr.PaneID = "w1:p1"
		if err := store.Create(tk); err != nil {
			t.Fatal(err)
		}
		ids[owner] = tk.ID
	}
	if err := store.SetMainProjects(a, []string{"shop"}); err != nil {
		t.Fatal(err)
	}
	check := func(want []string, args ...string) {
		t.Helper()
		out, err := runCLI(args...)
		if err != nil {
			out += err.Error()
		}
		for owner, id := range ids {
			if got := regexp.MustCompile(`\b` + id + `\b`).MatchString(out); got != slices.Contains(want, owner) {
				t.Errorf("%v: %s of %s named = %v in\n%s", args, id, owner, got, out)
			}
		}
	}
	shell := []string{repo, a, task.LabelOwner(repo, "b"), task.ProjectOwner("web"), task.ProjectOwner("shop")}
	check(shell, "cleanup", "--no-fetch")
	check(shell, "gc", "--older-than", "1m")
	t.Setenv("HRK_MAIN", strconv.Itoa(os.Getpid()))
	t.Setenv(runner.MainOwnerEnv, a)
	labelled := []string{a, task.ProjectOwner("shop")}
	check(labelled, "cleanup", "--no-fetch")
	check(labelled, "gc", "--older-than", "1m")
}
