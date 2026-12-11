package runner

import (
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

func TestCleanupMarksTheRequestMerged(t *testing.T) {
	r, _, _ := newTestRunner(t)
	tk, repo := worktreeTask(t, r, "feat/GCD-1-a")
	if _, err := r.Store.Update(tk.ID, func(x *task.Task) error {
		x.Project, x.Ticket = "demo-app", "GCD-1"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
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
	rec, err := project.Load(r.Store, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Requests[0].Status != project.RequestMerged ||
		rec.Decisions[len(rec.Decisions)-1].Text != "request GCD-1 merged: cleanup found branch feat/GCD-1-a merged into origin/main" {
		t.Errorf("after merge: %s %+v", rec.Requests[0].Status, rec.Decisions)
	}
	// A request runner's branch, or a task of no request, moves nothing.
	if project.RequestWorkMerged(r.Store, &task.Task{ID: "t9", Project: "demo-app", Ticket: "GCD-1", Status: task.Done}, "main", time.Now()) {
		t.Error("another task moved the request")
	}
}
