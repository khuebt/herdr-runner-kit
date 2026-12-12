package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// liveRequest records live project demo-app with request key at status,
// worked on by task id.
func liveRequest(t *testing.T, r *Runner, key, status, id string) {
	t.Helper()
	rec := project.NewRecord("demo-app")
	rec.Mode = project.ModeLive
	rec.Adoption = &project.Adoption{Commit: "0123456789abcdef0123456789abcdef01234567", At: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	rec.Requests = []project.Request{{Key: key, Class: "small", Route: project.RouteFix, Status: status, Tasks: []string{"t0", id}}}
	if err := project.Save(r.Store, rec); err != nil {
		t.Fatal(err)
	}
}

func requestStatus(t *testing.T, r *Runner) string {
	t.Helper()
	rec, err := project.Load(r.Store, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	return rec.Requests[0].Status
}

func TestDoneReportPutsTheRequestInReview(t *testing.T) {
	r, _, _ := newTestRunner(t)
	dir := plainDir(t)
	tk := running(t, r, SpawnOptions{Prompt: "x", Cwd: dir})
	if _, err := r.Store.Update(tk.ID, func(x *task.Task) error {
		x.Project, x.Ticket = "demo-app", "GCD-2"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	liveRequest(t, r, "GCD-2", project.RequestInProgress, tk.ID)
	r.StartAfter = func(string) error { return nil }
	if _, err := r.Report(tk.ID, ReportOptions{Status: task.Done, Summary: "Fixed."}); err != nil {
		t.Fatal(err)
	}
	if got := requestStatus(t, r); got != project.RequestInReview {
		t.Errorf("request after done = %s", got)
	}
	all, _, _ := r.Store.ReadEventsSince(0)
	if last := all[len(all)-1]; !strings.Contains(last.Summary, "Fixed. (request GCD-2 is in review: merge branch") {
		t.Errorf("done event = %q", last.Summary)
	}
}

// requestWork makes a repository with an origin, a worktree on branch
// from base and a done task of request key's work that owns them; with
// card, the branch commits the request's card.
func requestWork(t *testing.T, r *Runner, branch, base, key string, card bool) (*task.Task, string) {
	t.Helper()
	repo, wt := worktreeRepo(t, branch)
	if card {
		card := (project.RequestLayout{}).RequestCardPath(key)
		path := filepath.Join(wt, card)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("---\nkey: "+key+"\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, wt, "add", card)
		git(t, wt, "commit", "-q", "-m", "docs: card")
	}
	tk := finishedTask(t, r, repo, &task.Worktree{Path: wt, Branch: branch, Base: base})
	tk, err := r.Store.Update(tk.ID, func(x *task.Task) error {
		x.Project, x.Ticket = "demo-app", key
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tk, repo
}

func lastDecision(t *testing.T, r *Runner) string {
	t.Helper()
	rec, err := project.Load(r.Store, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Decisions) == 0 {
		return ""
	}
	return rec.Decisions[len(rec.Decisions)-1].Text
}

func TestCleanupMarksTheRequestMerged(t *testing.T) {
	r, _, _ := newTestRunner(t)
	tk, repo := requestWork(t, r, "feat/GCD-1-a", "main", "GCD-1", true)
	liveRequest(t, r, "GCD-1", project.RequestInReview, tk.ID)

	if it := cleanable(t, r, repo); it.Verdict != Unmerged {
		t.Fatalf("before merge: %+v", it)
	}
	if got := requestStatus(t, r); got != project.RequestInReview {
		t.Errorf("request before merge = %s", got)
	}
	git(t, repo, "push", "-q", "origin", "feat/GCD-1-a:main")
	if it := cleanable(t, r, repo); it.Verdict != Merged {
		t.Fatalf("after merge: %+v", it)
	}
	if got, d := requestStatus(t, r), lastDecision(t, r); got != project.RequestMerged ||
		d != "request GCD-1 merged: cleanup found branch feat/GCD-1-a merged into origin/main" {
		t.Errorf("after merge: %s %q", got, d)
	}
	// A request runner's branch, or a task of no request, moves nothing.
	if project.RequestWorkMerged(context.Background(), r.Store, &task.Task{ID: "t9", Project: "demo-app", Ticket: "GCD-1", RepoRoot: repo, Status: task.Done}, "main", "HEAD", time.Now()) {
		t.Error("another task moved the request")
	}
}

func TestCleanupLeavesTheRequestWithoutItsWork(t *testing.T) {
	for _, c := range []struct {
		name   string
		card   bool
		status task.Status
		req    string
	}{
		// A branch with no commit counts as merged, but holds no work.
		{"an empty branch", false, task.Done, project.RequestInReview},
		{"a runner that is not done", true, task.Failed, project.RequestInReview},
		{"a request not in review", true, task.Done, project.RequestInProgress},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, _, _ := newTestRunner(t)
			tk, repo := requestWork(t, r, "feat/GCD-1-a", "main", "GCD-1", c.card)
			if _, err := r.Store.Update(tk.ID, func(x *task.Task) error { x.Status = c.status; return nil }); err != nil {
				t.Fatal(err)
			}
			liveRequest(t, r, "GCD-1", c.req, tk.ID)
			git(t, repo, "push", "-q", "origin", "feat/GCD-1-a:main")
			if it := cleanable(t, r, repo); it.Verdict != Merged {
				t.Fatalf("verdict: %+v", it)
			}
			if got := requestStatus(t, r); got != c.req {
				t.Errorf("request = %s, want %s", got, c.req)
			}
		})
	}
}

func TestCleanupMarksTheRequestMergedIntoItsBase(t *testing.T) {
	r, _, _ := newTestRunner(t)
	tk, repo := requestWork(t, r, "feat/GCD-1-a", "develop", "GCD-1", true)
	git(t, repo, "branch", "develop", "main")
	git(t, repo, "push", "-q", "origin", "develop")
	liveRequest(t, r, "GCD-1", project.RequestInReview, tk.ID)
	if cleanable(t, r, repo); requestStatus(t, r) != project.RequestInReview {
		t.Fatalf("before merge: %s", requestStatus(t, r))
	}
	// Merged into develop, the project's branch.base, long before develop
	// reaches main.
	git(t, repo, "push", "-q", "origin", "feat/GCD-1-a:develop")
	if it := cleanable(t, r, repo); it.Verdict != Unmerged {
		t.Errorf("verdict against main: %+v", it)
	}
	if got, d := requestStatus(t, r), lastDecision(t, r); got != project.RequestMerged ||
		d != "request GCD-1 merged: cleanup found branch feat/GCD-1-a merged into origin/develop" {
		t.Errorf("after merge into develop: %s %q", got, d)
	}
}

func TestCleanupUsesRunnerCardAfterLayoutChanges(t *testing.T) {
	for _, source := range []string{"runner process", "recorded path", "previous report"} {
		t.Run(source, func(t *testing.T) {
			r, _, _ := newTestRunner(t)
			const (
				branch = "feat/GCD-1-a"
				rel    = "tickets/GCD-1.md"
			)
			tk, repo := requestWork(t, r, branch, "main", "GCD-1", false)
			wt := tk.Worktree.Path
			files := map[string]string{rel: "---\nkey: GCD-1\n---\n"}
			if source == "runner process" {
				process, err := project.RenderProcess(map[string]string{project.RequestsKey: "tickets"})
				if err != nil {
					t.Fatal(err)
				}
				files[project.ProcessPath] = string(process)
			}
			for file, content := range files {
				full := filepath.Join(wt, file)
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				git(t, wt, "add", "--", file)
			}
			git(t, wt, "commit", "-qm", "docs: request card")
			liveRequest(t, r, "GCD-1", project.RequestInReview, tk.ID)
			switch source {
			case "recorded path":
				if _, err := project.Update(r.Store, "demo-app", func(rec *project.Record) error {
					rec.Requests[0].Card = rel
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			case "previous report":
				if _, err := r.Store.Update(tk.ID, func(tk *task.Task) error {
					tk.Outputs = []string{filepath.Join(wt, rel)}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			git(t, repo, "push", "-q", "origin", branch+":main")
			if it := cleanable(t, r, repo); it.Verdict != Merged {
				t.Fatalf("after merge: %+v", it)
			}
			if got := requestStatus(t, r); got != project.RequestMerged || !strings.Contains(lastDecision(t, r), rel) {
				t.Errorf("request after merge: %s, %s", got, lastDecision(t, r))
			}
		})
	}
}
