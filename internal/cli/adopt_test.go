package cli

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/project"
)

// snapshot reads every file under dir, by path, to show that a command
// wrote nothing there.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		files[p] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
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
	if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
		t.Fatalf("facts created the state folder: %v", err)
	}

	// A registered project, by name: no file changes, in the state or the
	// repository.
	if _, err := runCLI("project", "register", dir, "--name", "demo-app"); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, stateDir)
	out, err = runCLI("project", "adopt", "facts", "demo-app")
	if err != nil || !strings.HasPrefix(out, "facts of demo-app ("+dir+")\n") ||
		!strings.Contains(out, "secret-looking tracked files (names only): .env.local\n") {
		t.Fatalf("facts by name: %v\n%s", err, out)
	}
	if strings.Contains(out, "never read") {
		t.Fatal("facts printed a secret-looking file's content")
	}
	if after := snapshot(t, stateDir); len(after) != len(before) {
		t.Fatalf("facts changed the state folder: %d files, then %d", len(before), len(after))
	} else {
		for p, data := range before {
			if after[p] != data {
				t.Fatalf("facts changed %s", p)
			}
		}
	}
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
