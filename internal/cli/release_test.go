package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/project"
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
	commitFiles(t, dir, map[string]string{project.RequestCardPath("GCD-25"): card("GCD-25", "Filter chats by agent (GCD-25).")})
	if err := os.WriteFile(filepath.Join(dir, project.RequestCardPath("GCD-26")), []byte(card("GCD-26", "internal")), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := runCLI("project", "request", "sync", "--project", "demo-app")
	if err != nil || !strings.Contains(got, "demo-app: committed the records and 1 request card(s) as ") {
		t.Fatalf("request sync: %q %v", got, err)
	}
	if files := gitIn(t, dir, "show", "--name-only", "--format=", "HEAD"); !strings.Contains(files, project.RequestCardPath("GCD-26")) ||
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
	if err := os.MkdirAll(filepath.Join(dir, project.RequestsDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, project.RequestCardPath("GCD-27")), []byte(card("GCD-27", "Export chats.")), 0o644); err != nil {
		t.Fatal(err)
	}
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
