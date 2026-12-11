package cli

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/project"
)

// factsSnapshot records every entry under dir, the folder itself included,
// with its mode, modification time and content, to show that a command
// wrote nothing there.
func factsSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		entry := fmt.Sprintf("%v %d", info.Mode(), info.ModTime().UnixNano())
		if !d.IsDir() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			entry += " " + string(data)
		}
		entries[p] = entry
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// assertSameState fails when the entries under dir differ from before.
func assertSameState(t *testing.T, what, dir string, before map[string]string) {
	t.Helper()
	after := factsSnapshot(t, dir)
	if !maps.Equal(before, after) {
		t.Fatalf("%s changed the state folder:\nbefore %v\nafter  %v", what, before, after)
	}
}

func TestProjectAdoptFacts(t *testing.T) {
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
	gitIn(t, dir, "init", "-q", "-b", "main")
	commitFiles(t, dir, map[string]string{"AGENTS.md": "# Agents\n", ".env.local": "never read\n"})
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "ABC-1 feat: start")

	// A path, before the kit has a state folder: it stays absent.
	out, err := runCLI("project", "adopt", "facts", dir, "--json", "--commits", "5")
	if err != nil {
		t.Fatalf("facts --json: %v %s", err, out)
	}
	var f project.Facts
	if err := json.Unmarshal([]byte(out), &f); err != nil {
		t.Fatalf("facts --json is not JSON: %v\n%s", err, out)
	}
	if f.Root != dir || f.Project != "" || f.Keys.Key != "ABC" || f.Keys.WithKey != 1 ||
		len(f.SecretNames) != 1 || f.SecretNames[0] != ".env.local" {
		t.Fatalf("facts: %+v", f)
	}
	if out, err := runCLI("project", "adopt", "facts", dir); err != nil || !strings.HasSuffix(out, "next: register and audit it: hrk project adopt "+dir+" --team <solo|small|large>\n") {
		t.Fatalf("facts of a path: %v\n%s", err, out)
	}
	if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
		t.Fatalf("facts created the state folder: %v", err)
	}

	// A registered project, by name: no file changes, in the state or the
	// repository.
	if _, err := runCLI("project", "register", dir, "--name", "demo-app"); err != nil {
		t.Fatal(err)
	}
	before := factsSnapshot(t, stateDir)
	out, err = runCLI("project", "adopt", "facts", "demo-app")
	if err != nil || !strings.HasPrefix(out, "facts of demo-app ("+dir+")\n") ||
		!strings.Contains(out, "secret-looking tracked files (names only): .env.local\n") || !strings.HasSuffix(out, "next: hrk project status demo-app\n") {
		t.Fatalf("facts by name: %v\n%s", err, out)
	}
	if strings.Contains(out, "never read") {
		t.Fatal("facts printed a secret-looking file's content")
	}
	assertSameState(t, "facts by name", stateDir, before)
	if status := gitIn(t, dir, "status", "--porcelain"); status != "" {
		t.Fatalf("facts changed the repository:\n%s", status)
	}

	// A path inside the registered project names it.
	if out, err := runCLI("project", "adopt", "facts", dir, "--json"); err != nil || !strings.Contains(out, `"project": "demo-app"`) {
		t.Fatalf("facts by path: %v\n%s", err, out)
	}
	if _, err := runCLI("project", "adopt", "facts", "no-such-app"); err == nil ||
		!strings.Contains(err.Error(), `"no-such-app" is neither a registered project nor a folder`) {
		t.Fatalf("unknown: %v", err)
	}
	if _, err := runCLI("project", "adopt", "facts", dir, "--commits", "0"); err == nil {
		t.Fatal("--commits 0 accepted")
	}
}

// factsRepo is a git repository with one commit, isolated from the user's
// git config.
func factsRepo(t *testing.T) string {
	t.Helper()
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
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "ABC-1 feat: start")
	return dir
}

// TestProjectAdoptFactsLeavesState runs facts against state folders that
// state.Open would create files in, chmod, lock, migrate or refuse: facts
// reads the registry file alone and changes none of them.
func TestProjectAdoptFactsLeavesState(t *testing.T) {
	dir := factsRepo(t)
	registry := func(schema int) string {
		return fmt.Sprintf(`{"schemaVersion": %d, "projects": [{"name": "demo-app", "path": %q, "registeredAt": "2026-12-01T00:00:00Z"}]}`, schema, dir)
	}
	for _, c := range []struct {
		name    string
		mode    fs.FileMode
		files   map[string]string
		arg     string
		project string
		warning string
	}{
		{name: "empty folder", mode: 0o755, arg: dir},
		{name: "read-only folder", mode: 0o555, arg: dir},
		{
			name: "older schema", mode: 0o755, arg: "demo-app", project: "demo-app",
			files: map[string]string{"state.json": `{"schemaVersion": 0}`, "projects.json": registry(0)},
		},
		{
			name: "corrupt state.json", mode: 0o700, arg: dir, project: "demo-app",
			files: map[string]string{"state.json": "{", "projects.json": registry(1)},
		},
		{
			name: "corrupt registry", mode: 0o700, arg: dir,
			files:   map[string]string{"projects.json": "{"},
			warning: "registry not read, so no project is named: parse ",
		},
		{
			name: "newer registry", mode: 0o700, arg: dir,
			files:   map[string]string{"state.json": `{"schemaVersion": 99}`, "projects.json": registry(99)},
			warning: "registry not read, so no project is named: projects.json uses schema 99",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			stateDir := filepath.Join(t.TempDir(), "state")
			if err := os.Mkdir(stateDir, 0o700); err != nil {
				t.Fatal(err)
			}
			for name, content := range c.files {
				if err := os.WriteFile(filepath.Join(stateDir, name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Chmod(stateDir, c.mode); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(stateDir, 0o700) })
			t.Setenv("HRK_STATE_DIR", stateDir)
			before := factsSnapshot(t, stateDir)
			out, err := runCLI("project", "adopt", "facts", c.arg, "--json")
			if err != nil {
				t.Fatalf("facts: %v\n%s", err, out)
			}
			var f project.Facts
			if err := json.Unmarshal([]byte(out), &f); err != nil {
				t.Fatalf("not JSON: %v\n%s", err, out)
			}
			if f.Root != dir || f.Project != c.project {
				t.Fatalf("root %q project %q, want %q %q", f.Root, f.Project, dir, c.project)
			}
			if c.warning != "" && !slices.ContainsFunc(f.Warnings, func(w string) bool { return strings.HasPrefix(w, c.warning) }) {
				t.Fatalf("warnings %q lack %q", f.Warnings, c.warning)
			}
			assertSameState(t, "facts", stateDir, before)
		})
	}
}
