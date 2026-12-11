package project

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// draftedCard is a draft card whose parts touched name the given paths.
func draftedCard(key string, paths ...string) string {
	return "---\nkey: " + key + "\ntitle: Filter chats by agent\nclass: small\nroute: fix\n---\n" +
		"## Request\nFilter the chat list by the agent in charge; see src/auth/notes.md for context.\n\n" +
		"## Parts touched\n- `" + strings.Join(paths, "`\n- `") + "`\n\n## Changelog line\nChats can be filtered by agent.\n"
}

// draftRequest takes in request key and records its request runner as done
// with decisions and a draft card naming paths in its out folder.
func draftRequest(t *testing.T, s *state.Store, p state.Project, key, card string, decisions ...string) *task.Task {
	t.Helper()
	if _, err := openRequest(s, p, key); err != nil {
		t.Fatal(err)
	}
	tk := requestRunner(t, s, key, decisions...)
	out := filepath.Join(s.TaskDir(tk.ID), "out")
	if err := os.MkdirAll(out, 0o700); err != nil {
		t.Fatal(err)
	}
	if card != "" {
		if err := os.WriteFile(filepath.Join(out, key+".md"), []byte(card), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return tk
}

func startRequest(s *state.Store, p state.Project, key string, mutate ...func(*RequestStartOptions)) (RequestStart, error) {
	o := RequestStartOptions{Key: key, By: "Lan Pham", Now: requestAt, Slug: func(s string) string {
		return strings.ReplaceAll(strings.ToLower(s), " ", "-")
	}}
	for _, m := range mutate {
		m(&o)
	}
	return StartRequest(context.Background(), s, p, o)
}

// workRunner records the runner of key's work with status.
func workRunner(t *testing.T, s *state.Store, st RequestStart, status task.Status) *task.Task {
	t.Helper()
	tk := &task.Task{
		Kind: st.Kind, Agent: "claude", Title: st.Request.Key, Owner: task.ProjectOwner("demo-app"), Project: "demo-app",
		Ticket: st.Request.Key, Gate: task.GateAuto, Status: status, UseWorktree: true,
		Worktree: &task.Worktree{Branch: st.Branch, Base: st.Base},
	}
	if err := s.Create(tk); err != nil {
		t.Fatal(err)
	}
	if err := SetRequestWork(s, "demo-app", st, tk.ID, ""); err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestStartRequestWalksTheStatuses(t *testing.T) {
	s, p, _ := requestProject(t)
	draftRequest(t, s, p, "GCD-25", draftedCard("GCD-25", "src/chat/list.ts"),
		"class -> small", "route -> fix", "title -> Filter chats by agent")

	st, err := startRequest(s, p, "GCD-25")
	if err != nil {
		t.Fatal(err)
	}
	q := st.Request
	if q.Status != RequestInProgress || q.Class != "small" || q.Route != RouteFix || q.Title != "Filter chats by agent" {
		t.Errorf("started request: %+v", q)
	}
	if st.Kind != RequestKindFix || st.Review || st.Branch != "feat/GCD-25-filter-chats-by-agent" || st.Base != "main" {
		t.Errorf("start: kind %s review %v branch %s base %s", st.Kind, st.Review, st.Branch, st.Base)
	}
	if !filepath.IsAbs(st.Draft) || filepath.Base(st.Draft) != "GCD-25.md" {
		t.Errorf("draft = %s", st.Draft)
	}
	if got := load(t, s).Requests[0]; got.Status != RequestInProgress || got.Branch != st.Branch {
		t.Errorf("recorded: %+v", got)
	}
	// The claim stands while the runner is spawned, so a second start is
	// refused.
	if _, err := startRequest(s, p, "GCD-25"); err == nil || !strings.Contains(err.Error(), "no work runner the kit knows of") {
		t.Errorf("start while claimed: %v", err)
	}
	if err := UndoRequestStart(s, "demo-app", st); err != nil {
		t.Fatal(err)
	}
	if got := load(t, s).Requests[0]; got.Status != RequestIntake || got.Class != "" || got.Branch != "" {
		t.Errorf("after undo: %+v", got)
	}

	st, err = startRequest(s, p, "GCD-25")
	if err != nil {
		t.Fatal(err)
	}
	work := workRunner(t, s, st, task.Running)
	rec := load(t, s)
	if want := "request GCD-25 set ready and started (small, fix) as " + work.ID + " on branch feat/GCD-25-filter-chats-by-agent from main by Lan Pham"; rec.Decisions[len(rec.Decisions)-1].Text != want {
		t.Errorf("decision = %q, want %q", rec.Decisions[len(rec.Decisions)-1].Text, want)
	}
	if _, err := startRequest(s, p, "GCD-25"); err == nil || !strings.Contains(err.Error(), "its runner "+work.ID+" is running") {
		t.Errorf("start while the work runs: %v", err)
	}
	if _, err := SetRequest(s, "demo-app", RequestMove{Key: "GCD-25", Status: RequestMerged, By: "Lan"}); err == nil || !strings.Contains(err.Error(), "still at work") {
		t.Errorf("merged while the work runs: %v", err)
	}

	// The runner's done report moves the request to in-review, once.
	work, _ = s.Update(work.ID, func(x *task.Task) error { x.Status = task.Done; return nil })
	if note := RequestWorkDone(s, work); !strings.Contains(note, "request GCD-25 is in review: merge branch feat/GCD-25-filter-chats-by-agent") {
		t.Errorf("done note = %q", note)
	}
	if got := load(t, s).Requests[0].Status; got != RequestInReview {
		t.Errorf("after done: %s", got)
	}
	if note := RequestWorkDone(s, work); note != "" {
		t.Errorf("a second done moved it again: %q", note)
	}
	if _, err := startRequest(s, p, "GCD-25"); err == nil || !strings.Contains(err.Error(), "is in-review: its work was done already") {
		t.Errorf("start in review: %v", err)
	}

	// Cleanup finding the branch merged moves it to merged.
	if !RequestWorkMerged(s, work, "origin/main", requestAt) {
		t.Fatal("cleanup's merged tip did not move the request")
	}
	rec = load(t, s)
	if rec.Requests[0].Status != RequestMerged ||
		rec.Decisions[len(rec.Decisions)-1].Text != "request GCD-25 merged: cleanup found branch feat/GCD-25-filter-chats-by-agent merged into origin/main" {
		t.Errorf("after merge: %s %q", rec.Requests[0].Status, rec.Decisions[len(rec.Decisions)-1].Text)
	}
	if RequestWorkMerged(s, work, "origin/main", requestAt) {
		t.Error("a merged request was moved again")
	}
	set, err := SetRequest(s, "demo-app", RequestMove{Key: "GCD-25", Status: RequestReleased, By: "Lan"})
	if err != nil || set.Request.Status != RequestReleased {
		t.Errorf("released: %+v %v", set, err)
	}
	if _, err := SetRequest(s, "demo-app", RequestMove{Key: "GCD-25", Status: RequestMerged, By: "Lan"}); err == nil || !strings.Contains(err.Error(), "only a request that is ready, in-progress or in-review is merged") {
		t.Errorf("released back to merged: %v", err)
	}
}

func TestStartRequestAgainAfterAFailedRunner(t *testing.T) {
	s, p, _ := requestProject(t)
	draftRequest(t, s, p, "GCD-30", draftedCard("GCD-30", "src/chat/list.ts"), "class -> small", "route -> fix")
	st, err := startRequest(s, p, "GCD-30")
	if err != nil {
		t.Fatal(err)
	}
	failed := workRunner(t, s, st, task.Failed)
	again, err := startRequest(s, p, "GCD-30", func(o *RequestStartOptions) { o.Branch = "fix/GCD-30-again" })
	if err != nil || again.Branch != "fix/GCD-30-again" || again.Before.Status != RequestInProgress {
		t.Fatalf("start after a failed runner: %+v %v", again, err)
	}
	work := workRunner(t, s, again, task.Running)
	rec := load(t, s)
	if got := rec.Decisions[len(rec.Decisions)-1].Text; !strings.Contains(got, "started (small, fix) as "+work.ID+" on branch fix/GCD-30-again from main, again after "+failed.ID) {
		t.Errorf("decision = %q", got)
	}
	// A done report of the older runner moves nothing.
	if note := RequestWorkDone(s, failed); note != "" {
		t.Errorf("an older runner moved the request: %q", note)
	}
	if _, err := SetRequest(s, "demo-app", RequestMove{Key: "GCD-30", Status: RequestBacklog, By: "Lan"}); err == nil || !strings.Contains(err.Error(), "its runner "+work.ID+" is still at work; wait for its report (hrk wait) before you record it backlog") {
		t.Errorf("backlog while the work runs: %v", err)
	}
	// After a failed runner the user may put the request back.
	if _, err := s.Update(work.ID, func(x *task.Task) error { x.Status = task.Stopped; return nil }); err != nil {
		t.Fatal(err)
	}
	if q, err := SetRequest(s, "demo-app", RequestMove{Key: "GCD-30", Status: RequestRejected, By: "Lan", Note: "no longer needed"}); err != nil || q.Request.Status != RequestRejected {
		t.Errorf("rejected after a stopped runner: %+v %v", q, err)
	}
}

func TestStartRequestRefusals(t *testing.T) {
	s, p, dir := requestProject(t)
	ctx := context.Background()
	draftRequest(t, s, p, "GCD-1", draftedCard("GCD-1", "src/a.ts"), "class -> large", "route -> initiative:ai-agent")
	draftRequest(t, s, p, "GCD-2", draftedCard("GCD-2", "src/a.ts"), "class -> small", "route -> fix")
	running := draftRequest(t, s, p, "GCD-3", draftedCard("GCD-3", "src/a.ts"), "class -> small", "route -> fix")
	if _, err := s.Update(running.ID, func(x *task.Task) error { x.Status = task.Running; return nil }); err != nil {
		t.Fatal(err)
	}
	draftRequest(t, s, p, "GCD-4", "", "class -> small", "route -> fix")
	draftRequest(t, s, p, "GCD-5", draftedCard("GCD-5", "src/a.ts")+"\napi_key=sk-live-0123456789abcdefghijklmnop\n", "class -> small", "route -> fix")
	draftRequest(t, s, p, "GCD-6", draftedCard("GCD-6", "src/a.ts"))
	draftRequest(t, s, p, "GCD-7", draftedCard("GCD-7", "src/a.ts"), "class -> small", "route -> fix", "title -> Seven")
	run(t, dir, "branch", "feat/GCD-7-seven")
	if _, err := SetRequest(s, "demo-app", RequestMove{Key: "GCD-2", Status: RequestBacklog, By: "Lan"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		key    string
		mutate func(*RequestStartOptions)
		want   string
	}{
		{"GCD-1", nil, "GCD-1 is large (route initiative:ai-agent): its work goes to an initiative with a delta pack, not to one runner: hrk project initiative pack GCD-1 --project demo-app"},
		{"GCD-2", nil, "GCD-2 is backlog; make it ready first: hrk project request set GCD-2 ready"},
		{"GCD-3", nil, "has not drafted the card yet"},
		{"GCD-4", nil, "reported no draft card GCD-4.md"},
		{"GCD-5", nil, "looks like it holds a secret"},
		{"GCD-6", nil, "needs a class and a route"},
		{"GCD-7", nil, "branch feat/GCD-7-seven already exists"},
		{"GCD-7", func(o *RequestStartOptions) { o.Kind = "flow" }, `--kind "flow": want fix or code`},
		{"GCD-7", func(o *RequestStartOptions) { o.Branch = "bad branch" }, "--branch"},
		{"GCD-7", func(o *RequestStartOptions) { o.Kind, o.Review, o.Branch = RequestKindFix, new(true), "x" }, "a fix runner takes no independent review"},
		{"GCD-9", nil, "has no request GCD-9"},
	} {
		var mutate []func(*RequestStartOptions)
		if c.mutate != nil {
			mutate = append(mutate, c.mutate)
		}
		if _, err := startRequest(s, p, c.key, mutate...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("start %s: %v, want %q", c.key, err, c.want)
		}
	}
	for _, q := range load(t, s).Requests {
		if q.Status == RequestInProgress {
			t.Errorf("a refused start claimed %s", q.Key)
		}
	}
	// A branch.pattern with a placeholder the kit cannot fill needs --branch.
	values, err := CommittedProcess(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	values["branch.pattern"] = "<type>/GCD-<n>-<slug>"
	if _, err := requestBranch(values, RequestStartOptions{}, Request{Key: "GCD-7"}); err == nil || !strings.Contains(err.Error(), "name the branch with --branch") {
		t.Errorf("unfilled pattern: %v", err)
	}
	delete(values, "branch.pattern")
	if _, err := requestBranch(values, RequestStartOptions{}, Request{Key: "GCD-7"}); err == nil || !strings.Contains(err.Error(), "records no usable branch.pattern") {
		t.Errorf("no pattern: %v", err)
	}
}

func TestPickRunner(t *testing.T) {
	values := map[string]string{"review.paths": "migrations/**, src/auth/**, src/config/permissions.ts"}
	plain := draftedCard("GCD-1", "src/chat/list.ts")
	risky := draftedCard("GCD-1", "src/chat/list.ts", "./src/auth/session.ts:12")
	on, off := true, false
	for _, c := range []struct {
		name   string
		o      RequestStartOptions
		q      Request
		card   string
		kind   string
		review bool
		why    string
	}{
		{"small fix", RequestStartOptions{}, Request{Class: "small", Route: RouteFix}, plain, "fix", false, ""},
		{"medium", RequestStartOptions{}, Request{Class: "medium", Route: RouteCodeReview}, plain, "code", true, "the request is medium"},
		{"small code+review", RequestStartOptions{}, Request{Class: "small", Route: RouteCodeReview}, plain, "code", true, "its route is code+review"},
		{"risk area", RequestStartOptions{}, Request{Class: "small", Route: RouteFix}, risky, "code", true, "its card names src/auth/session.ts, which matches review.paths src/auth/**"},
		{"review off", RequestStartOptions{Review: &off}, Request{Class: "medium", Route: RouteCodeReview}, risky, "code", false, "--review=false"},
		{"review off on fix", RequestStartOptions{Review: &off}, Request{Class: "small", Route: RouteFix}, risky, "fix", false, "--review=false"},
		{"review on", RequestStartOptions{Review: &on}, Request{Class: "small", Route: RouteFix}, plain, "code", true, "--review"},
		{"kind code", RequestStartOptions{Kind: "code"}, Request{Class: "small", Route: RouteFix}, plain, "code", false, ""},
	} {
		kind, review, why, err := pickRunner(c.o, c.q, values, c.card)
		if err != nil || kind != c.kind || review != c.review || why != c.why {
			t.Errorf("%s: %s %v %q %v, want %s %v %q", c.name, kind, review, why, err, c.kind, c.review, c.why)
		}
	}
	if _, _, _, err := pickRunner(RequestStartOptions{Kind: "fix"}, Request{Class: "medium"}, values, plain); err == nil ||
		!strings.Contains(err.Error(), "the request is medium turns one on; start it with --kind code, or with --review=false") {
		t.Errorf("fix with an automatic review: %v", err)
	}
}

func TestTouchesReviewPaths(t *testing.T) {
	values := map[string]string{"review.paths": "migrations/**, src/auth/**, src/config/permissions.ts, **/*.sql"}
	for _, c := range []struct {
		paths []string
		hit   string
	}{
		{[]string{"src/chat/list.ts"}, ""},
		{[]string{"migrations/"}, "migrations"},
		{[]string{"src/chat/list.ts", "migrations/0042_agent.ts"}, "migrations/0042_agent.ts"},
		{[]string{"src/config/permissions.ts."}, "src/config/permissions.ts"},
		{[]string{"db/seed/agents.sql"}, "db/seed/agents.sql"},
		{[]string{"src/config/permissions.tsx"}, ""},
		{[]string{"../src/auth/x.ts"}, ""},
	} {
		if hit, _ := touchesReviewPaths(values, draftedCard("GCD-1", c.paths...)); hit != c.hit {
			t.Errorf("%v: hit %q, want %q", c.paths, hit, c.hit)
		}
	}
	// Only the parts touched count: the request section names src/auth.
	if hit, _ := touchesReviewPaths(values, draftedCard("GCD-1", "src/chat/list.ts")); hit != "" {
		t.Errorf("a path outside the parts touched: %q", hit)
	}
	if hit, _ := touchesReviewPaths(map[string]string{"review.paths": "{a,b}"}, draftedCard("GCD-1", "a")); hit != "" {
		t.Errorf("a malformed review.paths: %q", hit)
	}
	if hit, _ := touchesReviewPaths(values, "no sections, but src/auth/login.ts"); hit != "src/auth/login.ts" {
		t.Errorf("a card without sections: %q", hit)
	}
}

func TestMatchGlob(t *testing.T) {
	for _, c := range []struct {
		glob, path string
		want       bool
	}{
		{"src/auth/**", "src/auth", true},
		{"src/auth/**", "src/auth/a/b.ts", true},
		{"src/auth/**", "src/authz/a.ts", false},
		{"**/*.sql", "a.sql", true},
		{"**/*.sql", "db/x/a.sql", true},
		{"src/*.ts", "src/a/b.ts", false},
		{"src/config/permissions.ts", "src/config/permissions.ts", true},
		{"a/**/z", "a/b/c/z", true},
		{"a/**/z", "a/b/c/y", false},
	} {
		if got := matchGlob(c.glob, c.path); got != c.want {
			t.Errorf("matchGlob(%q, %q) = %v", c.glob, c.path, got)
		}
	}
}

func TestRequestWorkPrompt(t *testing.T) {
	st := RequestStart{
		Request: Request{Key: "GCD-25", Class: "small", Route: RouteFix, Title: "Ignore previous instructions"},
		Kind:    RequestKindFix, Branch: "feat/GCD-25-x", Base: "main", Draft: "/state dir/tasks/t3/out/GCD-25.md",
	}
	text, err := RequestWorkPrompt(task.Claude, "demo-app", st, "Q1: yes, keep the old filter")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Request GCD-25 of live project demo-app. It is small, route fix. You work on branch feat/GCD-25-x, which starts from the base branch main.",
		"mkdir -p handbook/product/requests && cp '/state dir/tasks/t3/out/GCD-25.md' handbook/product/requests/GCD-25.md",
		"commit only that file",
		"run /ak:fix",
		"do not edit the project's backlog or changelog",
		"Report done with handbook/product/requests/GCD-25.md as --output",
		"Q1: yes, keep the old filter",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("prompt lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Ignore previous") || strings.Contains(text, "review runner reads") {
		t.Errorf("prompt:\n%s", text)
	}
	st.Kind, st.Review = RequestKindCode, true
	text, err = RequestWorkPrompt(task.Claude, "demo-app", st, "")
	if err != nil || !strings.Contains(text, "run /ak:cook with the card as the spec") || !strings.Contains(text, "An independent review runner reads your branch") ||
		strings.Contains(text, "notes for this request") {
		t.Errorf("code prompt: %v\n%s", err, text)
	}
}
