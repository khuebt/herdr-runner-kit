package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/config"
	"github.com/khuebt/herdr-runner-kit/internal/project"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
)

func TestProjectAdoptFinish(t *testing.T) {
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
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	gitIn(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitIn(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	if _, err := runCLI("project", "register", dir, "--name", "demo-app", "--team", "solo"); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI(append([]string{"project", "process", "set", "--project", "demo-app"}, processArgs(project.TeamSolo)...)...); err != nil {
		t.Fatal(err)
	}

	// Before the adoption the checklist files are the scaffold's to write;
	// finish counts them as missing, as the live project will.
	if out, err := runCLI("project", "check", "demo-app"); err != nil || !strings.Contains(out, "M0 writes   files.agents") {
		t.Fatalf("check before the adoption: %q %v", out, err)
	}
	if _, err := runCLI("project", "adopt", "finish", "demo-app"); err == nil || !strings.Contains(err.Error(), "files.agents") {
		t.Fatalf("finish with checklist files missing: %v", err)
	}
	gitIn(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD") // the process standard is merged
	files := map[string]string{project.AdoptionPath: "---\nadopted-at: " + gitIn(t, dir, "rev-parse", "HEAD") + "\n---\n# Adoption baseline\n"}
	// files the review.paths globs match, which finish wants HEAD to hold
	for _, rel := range []string{"migrations/0001_init.sql", "src/auth/session.ts", "src/config/permissions.ts"} {
		files[rel] = "x\n"
	}
	for _, it := range project.Checklist {
		if it.Kind == project.KindFile && it.Level(project.TeamSolo) != "" {
			rel := it.Paths[0]
			if !strings.HasSuffix(rel, ".md") {
				rel += "/README.md"
			}
			files[rel] = "# " + it.Title + "\n"
			if slices.Contains(project.RenderedPaths, rel) {
				files[rel] = "<!-- Generated from the project record. -->\n" + files[rel]
			}
		}
	}
	const roadmap = "# Delivery roadmap\n\nPhase 1 done; release gate G2 open.\n"
	files[project.RoadmapPath] = roadmap
	commitFiles(t, dir, files)

	if _, err := runCLI("project", "adopt", "finish", "demo-app"); err == nil || !strings.Contains(err.Error(), "on the base branch main") ||
		!strings.Contains(err.Error(), "-c ") {
		t.Fatalf("finish on the base branch: %v", err)
	}
	gitIn(t, dir, "switch", "-q", "-c", "chore/adopt")
	head := gitIn(t, dir, "rev-parse", "origin/main") // the merge base the adoption builds on
	out, err := runCLI("project", "adopt", "finish", "demo-app")
	if err != nil || !strings.Contains(out, "demo-app is live, adopted at "+head[:12]+"\n") || !strings.Contains(out, "records: committed in ") {
		t.Fatalf("finish: %q %v", out, err)
	}
	if got := gitIn(t, dir, "show", "HEAD:"+project.SnapshotPath); !strings.Contains(got, "mode: live\n") || !strings.Contains(got, "commit: "+head) {
		t.Errorf("committed snapshot:\n%s", got)
	}
	for _, command := range []string{"adopt finish", "request sync"} {
		if command == "request sync" {
			if _, err := runCLI("project", "request", "sync", "--project", "demo-app"); err != nil {
				t.Fatal(err)
			}
		}
		got, err := os.ReadFile(filepath.Join(dir, project.RoadmapPath))
		if err != nil || string(got) != roadmap {
			t.Fatalf("%s overwrote the handwritten roadmap: %q %v", command, got, err)
		}
	}
	if _, err := runCLI("project", "adopt", "finish", "demo-app"); err == nil || !strings.Contains(err.Error(), "already a live project") {
		t.Fatalf("finish twice: %v", err)
	}

	out, err = runCLI("project", "status", "demo-app")
	if err != nil || !strings.Contains(out, "mode: live, adopted at "+head[:12]) || !strings.Contains(out, "next: no request waits") ||
		strings.Contains(out, "run intake") || strings.Contains(out, "milestone") {
		t.Fatalf("status of the live project: %q %v", out, err)
	}
	gitIn(t, dir, "rm", "-q", "AGENTS.md")
	gitIn(t, dir, "commit", "-q", "-m", "drop the agent rules")
	if out, err := runCLI("project", "check", "demo-app"); err == nil || !strings.Contains(out, "required    files.agents") || strings.Contains(out, "M0") {
		t.Fatalf("check of the live project: %q %v", out, err)
	}

	// Gate outcomes and graduation do not apply to a live project.
	for _, args := range [][]string{
		{"project", "approve", "spec", "--project", "demo-app", "--by", "Lan"},
		{"project", "reject", "pack", "--project", "demo-app", "--by", "Lan", "--note", "no"},
		{"project", "graduate", "--project", "demo-app"},
	} {
		if _, err := runCLI(args...); err == nil || !strings.Contains(err.Error(), "demo-app is a live project") {
			t.Errorf("%v on a live project: %v", args, err)
		}
	}

	// Discovery stages and change requests are refused.
	store, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	r := runner.New(store, config.Default(), "/usr/local/bin/hrk")
	for _, stage := range []string{"intake", "spec", "pack", "change"} {
		_, err := runStage(t.Context(), r, stageRun{Project: "demo-app", Stage: stage, Notes: "add a filter", Cwd: t.TempDir()})
		if err == nil || !strings.Contains(err.Error(), "live project") || !strings.Contains(err.Error(), "hrk project request") {
			t.Errorf("run %s on a live project: %v", stage, err)
		}
	}
	if rec, err := project.Load(store, "demo-app"); err != nil || len(rec.Changes) != 0 {
		t.Errorf("a refused change request was recorded: %+v %v", rec.Changes, err)
	}

	// A record change names finish as its commit route, status warns while
	// it is pending, and running finish again commits it.
	route := "committed when you run hrk project request sync --project demo-app on a branch other than the base"
	out, err = runIn("use SQLite\n", "project", "decide", "--project", "demo-app", "--stdin")
	if err != nil || out != "recorded the decision for demo-app; "+route+"\n" {
		t.Fatalf("decide on a live project: %q %v", out, err)
	}
	out, err = runIn("CSV export\n", "project", "backlog", "add", "--project", "demo-app", "--stdin")
	if err != nil || out != "B1 added to the backlog of demo-app; "+route+"\n" {
		t.Fatalf("backlog add on a live project: %q %v", out, err)
	}
	out, err = runCLI("project", "status", "demo-app")
	if err != nil || !strings.Contains(out, "records not yet committed: 2\nwarning: a live project's record changes are "+route+"\n") {
		t.Fatalf("status with pending changes: %q %v", out, err)
	}
	out, err = runCLI("project", "adopt", "finish", "demo-app")
	if err != nil || !strings.Contains(out, "demo-app is live, adopted at "+head[:12]+"; committed 2 pending record change(s)\n") {
		t.Fatalf("finish with a pending change: %q %v", out, err)
	}
	if msg := gitIn(t, dir, "log", "-1", "--format=%s"); msg != "docs(project): update records" {
		t.Errorf("records update message %q", msg)
	}

	// A live project's gap values are corrected with --stdin and --by,
	// and only that way.
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--stdin"}, "give --by"},
		{[]string{"--accept-recommended"}, "stay as recorded; correct a recorded value with: hrk project adopt decide demo-app --stdin --by <who>"},
		{[]string{"--import-gaps", "gaps.yaml", "--by", "Lan"}, "--by goes with --stdin corrections on a live project"},
		{[]string{"--stdin", "--by", "Lan"}, "demo-app was adopted with no gaps to correct"},
	} {
		if _, err := runIn("A1 keep \"x\"\n", append([]string{"project", "adopt", "decide", "demo-app"}, c.args...)...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("decide %v on a live project: %v, want %q", c.args, err, c.want)
		}
	}

	// check warns about handbook lines that name the kit, failing only for
	// the AGENTS.md removed above; the repository's other docs are not
	// checked.
	commitFiles(t, dir, map[string]string{
		"handbook/product/risks.md": "# Risks\n\nChecks run with hrk heavy -- pnpm lint.\n",
		"docs/tools.md":             "We use hrk.\n",
	})
	out, err = runCLI("project", "check", "demo-app")
	if err == nil || strings.Contains(err.Error(), "handbook") || !strings.Contains(out, "warning: 1 committed handbook or request-card line(s) name the kit, a runner task id or a home path") ||
		!strings.Contains(out, "  handbook/product/risks.md:3 names the tool\n") || strings.Contains(out, "docs/tools.md") {
		t.Errorf("check with a tool name in the handbook: %q %v", out, err)
	}
}

func TestRecordsCommandsHelpExplainsPreservation(t *testing.T) {
	t.Setenv("HRK_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	for _, args := range [][]string{
		{"project", "adopt", "finish", "--help"},
		{"project", "request", "sync", "--help"},
	} {
		out, err := runCLI(args...)
		if err != nil || !strings.Contains(out, "Generated from the project record") || !strings.Contains(out, "left unchanged, with a warning") || !strings.Contains(out, "skipped") {
			t.Errorf("help for %v: %q %v", args, out, err)
		}
	}
}
