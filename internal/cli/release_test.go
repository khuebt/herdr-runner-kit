package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

func TestProjectRequestSyncAndReleaseNotes(t *testing.T) {
	r, dir := liveRunner(t)
	if _, err := project.Update(r.Store, "demo-app", func(rec *project.Record) error {
		rec.Requests = append(rec.Requests,
			project.Request{Key: "GCD-25", Title: "Filter chats", Status: project.RequestMerged},
			project.Request{Key: "GCD-26", Title: "Later", Status: project.RequestBacklog})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	card := func(key, line string) string {
		return "---\nkey: " + key + "\n---\n## Request\nWhy.\n\n## Changelog line\n" + line + "\n"
	}
	commitFiles(t, dir, map[string]string{(project.RequestLayout{}).RequestCardPath("GCD-25"): card("GCD-25", "Filter chats by agent (GCD-25).")})
	if err := os.WriteFile(filepath.Join(dir, (project.RequestLayout{}).RequestCardPath("GCD-26")), []byte(card("GCD-26", "internal")), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := runCLI("project", "request", "sync", "--project", "demo-app")
	if err != nil || !strings.Contains(got, "demo-app: committed the records and 1 request card(s) as ") {
		t.Fatalf("request sync: %q %v", got, err)
	}
	if files := gitIn(t, dir, "show", "--name-only", "--format=", "HEAD"); !strings.Contains(files, (project.RequestLayout{}).RequestCardPath("GCD-26")) ||
		!strings.Contains(files, project.BacklogPath) {
		t.Errorf("sync commit:\n%s", files)
	}

	got, err = runCLI("project", "release", "notes", "--project", "demo-app", "--version", "v1.0.0", "--date", "2026-12-12")
	if err != nil || !strings.Contains(got, "demo-app: wrote 1 line(s) under ## v1.0.0 — 2026-12-12 at the top of CHANGELOG.md") ||
		!strings.Contains(got, "\n- Filter chats by agent.\nreleased: GCD-25\n") {
		t.Fatalf("release notes: %q %v", got, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "CHANGELOG.md")); err != nil || string(data) != "# Changelog\n\n## v1.0.0 — 2026-12-12\n\n- Filter chats by agent.\n" {
		t.Errorf("changelog: %q %v", data, err)
	}

	// On the base branch both commit points refuse.
	gitIn(t, dir, "switch", "-q", "main")
	if _, err := project.Update(r.Store, "demo-app", func(rec *project.Record) error {
		rec.Requests = append(rec.Requests, project.Request{Key: "GCD-27", Status: project.RequestMerged})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	commitFiles(t, dir, map[string]string{(project.RequestLayout{}).RequestCardPath("GCD-27"): card("GCD-27", "Export chats.")})
	for _, args := range [][]string{
		{"project", "request", "sync", "--project", "demo-app"},
		{"project", "release", "notes", "--project", "demo-app", "--version", "v1.0.1"},
	} {
		if _, err := runCLI(args...); err == nil || !strings.Contains(err.Error(), "on the base branch main") {
			t.Errorf("%s on the base branch: %v", strings.Join(args[:3], " "), err)
		}
	}
	if _, err := runCLI("project", "release", "notes", "--project", "demo-app", "--version", "v1.0.1", "--date", "12/12/2026"); err == nil ||
		!strings.Contains(err.Error(), "--date") {
		t.Errorf("bad date: %v", err)
	}
}

func TestProjectRequestSyncAndReleaseWithBothCardFolders(t *testing.T) {
	r, dir := liveRunner(t)
	const folder = "tickets"
	legacy := project.RequestLayout{}
	card := func(key, line string) string {
		return "---\nkey: " + key + "\n---\n## Changelog line\n" + line + "\n"
	}
	commitFiles(t, dir, map[string]string{
		legacy.RequestCardPath("GCD-24"): card("GCD-24", "internal"),
		legacy.RequestCardPath("GCD-25"): card("GCD-25", "Keep the original filters."),
		legacy.RequestCardPath("GCD-27"): card("GCD-27", "An older copy."),
	})
	if _, err := runCLI("project", "process", "set", "--project", "demo-app", "files.requests="+folder); err != nil {
		t.Fatal(err)
	}
	draft := draftedRequest(t, r, "GCD-26", nil, "class -> small", "route -> fix")
	if _, err := runCLI("project", "request", "set", "GCD-26", "backlog", "--project", "demo-app"); err != nil {
		t.Fatal(err)
	}
	if _, err := project.Update(r.Store, "demo-app", func(rec *project.Record) error {
		rec.Requests = append(rec.Requests, project.Request{Key: "GCD-24", Status: project.RequestBacklog})
		for _, key := range []string{"GCD-25", "GCD-27"} {
			rec.Requests = append(rec.Requests, project.Request{Key: key, Status: project.RequestMerged})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	commitFiles(t, dir, map[string]string{
		folder + "/GCD-27.md": card("GCD-27", "Add a new filter.") + "\n## Notes\nDrafted with hrk.\n",
		folder + "/README.md": "The hrk command for this folder.\n",
	})
	facts, err := runCLI("project", "adopt", "facts", "demo-app")
	if err != nil || !strings.Contains(strings.Join(strings.Fields(facts), " "), "found files.requests "+folder) {
		t.Fatalf("adopt facts does not show the configured folder: %q %v", facts, err)
	}

	out, err := runCLI("project", "request", "sync", "--project", "demo-app")
	if err != nil || !strings.Contains(out, "GCD-26: copied the draft card of its request runner to "+folder+"/GCD-26.md") {
		t.Fatalf("sync: %q %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, legacy.RequestCardPath("GCD-26"))); !os.IsNotExist(err) {
		t.Errorf("sync wrote a new card in the legacy folder: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(r.Store.TaskDir(draft.ID), "out", "GCD-26.md"))
	if err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, dir, "show", "HEAD:"+folder+"/GCD-26.md"); got != strings.TrimSpace(string(data)) {
		t.Errorf("committed card differs from the draft: %q", got)
	}
	backlog := gitIn(t, dir, "show", "HEAD:"+project.BacklogPath)
	for _, link := range []string{
		"[GCD-24](requests/GCD-24.md)", "[GCD-25](requests/GCD-25.md)",
		"[GCD-26](../../tickets/GCD-26.md)", "[GCD-27](../../tickets/GCD-27.md)",
	} {
		if !strings.Contains(backlog, link) {
			t.Errorf("backlog lacks %s", link)
		}
	}
	out, err = runCLI("project", "check", "demo-app")
	if err != nil || !strings.Contains(out, folder+"/GCD-27.md:") || strings.Contains(out, folder+"/README.md:") {
		t.Fatalf("project check did not scan the configured folder outside the handbook: %q %v", out, err)
	}

	out, err = runCLI("project", "release", "notes", "--project", "demo-app", "--version", "v1.0.0")
	if err != nil || !strings.Contains(out, "- Keep the original filters.\n- Add a new filter.") ||
		strings.Contains(out, "An older copy.") {
		t.Fatalf("release notes: %q %v", out, err)
	}

	for _, c := range []struct{ key, path string }{
		{"GCD-24", legacy.RequestCardPath("GCD-24")}, {"GCD-26", folder + "/GCD-26.md"},
	} {
		if _, err := project.Update(r.Store, "demo-app", func(rec *project.Record) error {
			for i := range rec.Requests {
				if rec.Requests[i].Key == c.key {
					rec.Requests[i].Status = project.RequestInReview
					rec.Requests[i].Tasks = []string{draft.ID}
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		work := &task.Task{
			ID: draft.ID, Project: "demo-app", Ticket: c.key, RepoRoot: dir,
			Kind: project.RequestKindCode, Status: task.Done, UseWorktree: true,
		}
		if !project.RequestWorkMerged(t.Context(), r.Store, work, "main", gitIn(t, dir, "rev-parse", "HEAD"), time.Now()) {
			t.Errorf("cleanup could not find the committed card at %s", c.path)
		}
	}
}

func TestProjectRequestSyncReusesCardAcrossLayouts(t *testing.T) {
	for _, source := range []string{"checkout", "side branch", "origin/main"} {
		t.Run(source, func(t *testing.T) {
			r, dir := liveRunner(t)
			const (
				key    = "GCD-25"
				edited = "---\nkey: GCD-25\n---\n## Changelog line\nKeep the edited filters.\n"
				custom = "tickets/GCD-25.md"
			)
			legacy := (project.RequestLayout{}).RequestCardPath(key)
			if source != "checkout" {
				gitIn(t, dir, "switch", "-qc", "edit-card", "main")
				commitFiles(t, dir, map[string]string{legacy: edited})
				if source == "origin/main" {
					gitIn(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
				}
				gitIn(t, dir, "switch", "-q", "chore/adopt")
				if source == "origin/main" {
					gitIn(t, dir, "branch", "-D", "edit-card")
				}
			}
			if _, err := runCLI("project", "process", "set", "--project", "demo-app", "files.requests=tickets"); err != nil {
				t.Fatal(err)
			}
			if source == "checkout" {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, legacy)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, legacy), []byte(edited), 0o644); err != nil {
					t.Fatal(err)
				}
				// Sync must find this card even without a draft.
				if _, err := project.Update(r.Store, "demo-app", func(rec *project.Record) error {
					rec.Requests = append(rec.Requests, project.Request{Key: key, Status: project.RequestBacklog})
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			} else {
				draftedRequest(t, r, key, nil, "class -> small", "route -> fix")
				if _, err := runCLI("project", "request", "set", key, "backlog", "--project", "demo-app"); err != nil {
					t.Fatal(err)
				}
			}
			out, err := runCLI("project", "request", "sync", "--project", "demo-app")
			if err != nil || !strings.Contains(out, legacy) {
				t.Errorf("sync did not report reuse of %s: %q %v", legacy, out, err)
			}
			if _, err := os.Stat(filepath.Join(dir, custom)); !os.IsNotExist(err) {
				t.Errorf("sync created a duplicate: %v", err)
			}
			if got := gitIn(t, dir, "show", "HEAD:"+project.BacklogPath); !strings.Contains(got, "[GCD-25](requests/GCD-25.md)") {
				t.Errorf("backlog did not link to the existing card: %s", got)
			}
			if source != "checkout" {
				branch := source
				if source == "side branch" {
					branch = "edit-card"
				}
				gitIn(t, dir, "merge", "-q", "--no-edit", branch)
			}
			if got := gitIn(t, dir, "show", "HEAD:"+legacy); got != strings.TrimSpace(edited) {
				t.Errorf("edited card: %q", got)
			}
		})
	}
}

func TestProjectBacklogEncodesRequestFolder(t *testing.T) {
	r, dir := liveRunner(t)
	if _, err := runCLI("project", "process", "set", "--project", "demo-app", "files.requests=tickets&copy;"); err != nil {
		t.Fatal(err)
	}
	draftedRequest(t, r, "GCD-25", nil, "class -> small", "route -> fix")
	if _, err := runCLI("project", "request", "set", "GCD-25", "backlog", "--project", "demo-app"); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI("project", "request", "sync", "--project", "demo-app"); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, dir, "show", "HEAD:"+project.BacklogPath); !strings.Contains(got, "[GCD-25](../../tickets%26copy%3B/GCD-25.md)") {
		t.Errorf("backlog destination can be decoded as a Markdown entity: %s", got)
	}
}

func TestProjectRequestSyncRemovesDraftWhenGitAddFails(t *testing.T) {
	const card = "tickets/GCD-25.md"
	for _, blocked := range []string{card, project.BacklogPath} {
		t.Run(blocked, func(t *testing.T) {
			r, dir := liveRunner(t)
			if _, err := runCLI("project", "process", "set", "--project", "demo-app", "files.requests=tickets"); err != nil {
				t.Fatal(err)
			}
			draftedRequest(t, r, "GCD-25", nil, "class -> small", "route -> fix")
			if _, err := runCLI("project", "request", "set", "GCD-25", "backlog", "--project", "demo-app"); err != nil {
				t.Fatal(err)
			}
			commitFiles(t, dir, map[string]string{".gitattributes": blocked + " filter=refuse\n"})
			gitIn(t, dir, "config", "filter.refuse.clean", "false")
			gitIn(t, dir, "config", "filter.refuse.required", "true")
			if _, err := runCLI("project", "request", "sync", "--project", "demo-app"); err == nil || !strings.Contains(err.Error(), "git add") {
				t.Fatalf("sync did not report the staging failure: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, card)); !os.IsNotExist(err) {
				t.Errorf("staging failure left a copied draft: %v", err)
			}
			if staged := gitIn(t, dir, "diff", "--cached", "--name-only", "--", card); staged != "" {
				t.Errorf("staging failure left a staged draft: %q", staged)
			}
		})
	}
}
