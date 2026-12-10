package project

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// secretMarker is the content of the tracked secret-looking file: facts
// must never print it.
const secretMarker = "facts-must-not-read-this"

// commitAll writes files and commits them with message.
func commitAll(t *testing.T, dir, message string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		writeFile(t, dir, rel, content)
		run(t, dir, "add", rel)
	}
	run(t, dir, "commit", "-q", "--allow-empty", "-m", message)
}

// liveRepo builds a repository that looks like a running project: ticket
// keys, a merge, a squash and a rebased commit, branches and tags, docs,
// CI, scripts, migrations, ignore rules and a tracked secret-looking name.
// origin/HEAD points at main.
func liveRepo(t *testing.T) string {
	t.Helper()
	dir := newRepo(t)
	commitAll(t, dir, "chore: layout", map[string]string{
		".gitignore":                 "plans/\n",
		"AGENTS.md":                  "# Agents\n",
		"docs/architecture.md":       "# Architecture\n",
		"bitbucket-pipelines.yml":    "pipelines: {}\n",
		".github/workflows/ci.yml":   "on: push\n",
		"package.json":               `{"scripts": {"test": "vitest run", "check": "pnpm lint && pnpm test", "deploy": "deploy --token abc123def --api-key abcdef123456", "db": "run --password hunter2"}}`,
		"config/.env.production":     "TOKEN=" + secretMarker + "\n",
		".env.example":               "TOKEN=\n",
		"certs/server.pem":           secretMarker + "\n",
		"src/platform/secret-box.ts": "export {}\n",
	})
	commitAll(t, dir, "ABC-1 feat: one", map[string]string{
		"packages/db/prisma/migrations/20260101000000_init/migration.sql":  "--\n",
		"packages/db/prisma/migrations/20261206160000_files/migration.sql": "--\n",
		"packages/db/prisma/migrations/migration_lock.toml":                "--\n",
		"drizzle/0001_a.sql":         "--\n",
		"drizzle/0072_kpi.sql":       "--\n",
		"drizzle/meta/_journal.json": "{}\n",
	})
	commitAll(t, dir, "ABC-2 fix: two\n\nAlso ABC-2 again.", nil)
	commitAll(t, dir, "docs: UTF-8 and ISO-8601 dates", nil)
	commitAll(t, dir, "XYZ-9 feat: other team", nil)
	commitAll(t, dir, "feat: squashed (#12)", nil)
	run(t, dir, "commit", "-q", "--allow-empty", "--author", "Other <o@o>", "-m", "fix: rebased onto main")
	run(t, dir, "checkout", "-q", "-b", "feat/ABC-3-merge")
	commitAll(t, dir, "ABC-3 feat: merged in", nil)
	run(t, dir, "checkout", "-q", "main")
	run(t, dir, "merge", "-q", "--no-ff", "-m", "Merged in feat/ABC-3-merge (pull request #13)", "feat/ABC-3-merge")
	for _, b := range []string{"ABC-4-thing", "release/20261201", "release/20261209-1", "develop"} {
		run(t, dir, "branch", b)
	}
	for _, tag := range []string{"v1.0.0", "v1.2.0"} {
		run(t, dir, "tag", tag, "HEAD~3")
	}
	run(t, dir, "tag", "v1.10.0", "HEAD~1")
	origin := filepath.Join(t.TempDir(), "origin.git")
	run(t, dir, "init", "-q", "--bare", origin)
	run(t, dir, "remote", "add", "origin", origin)
	run(t, dir, "push", "-q", "origin", "main", "develop", "feat/ABC-3-merge")
	run(t, dir, "fetch", "-q", "origin")
	run(t, dir, "remote", "set-head", "origin", "main")
	writeFile(t, dir, "README.md", "# Demo\n") // in the checkout only
	if err := os.Chmod(filepath.Join(dir, "config", ".env.production"), 0); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestReadFacts(t *testing.T) {
	dir := liveRepo(t)
	f, err := ReadFacts(context.Background(), filepath.Join(dir, "docs"), DefaultFactsCommits)
	if err != nil {
		t.Fatal(err)
	}
	if f.Root != dir || f.OriginHead != "origin/main" || f.DefaultBranch != "main" || f.History != "origin/main" {
		t.Fatalf("root and default branch: %+v", f)
	}
	wantGroups := []BranchGroup{
		{Prefix: "", Branches: []string{"develop", "main"}},
		{Prefix: "release/", Branches: []string{"release/20261201", "release/20261209-1"}},
		{Prefix: "ABC-", Branches: []string{"ABC-4-thing"}},
		{Prefix: "feat/", Branches: []string{"feat/ABC-3-merge"}},
	}
	if !slices.EqualFunc(f.Branches, wantGroups, func(a, b BranchGroup) bool {
		return a.Prefix == b.Prefix && slices.Equal(a.Branches, b.Branches)
	}) {
		t.Fatalf("branches: %+v", f.Branches)
	}
	if !slices.Equal(f.ReleaseBranches, []string{"release/20261201", "release/20261209-1"}) {
		t.Fatalf("release branches: %v", f.ReleaseBranches)
	}
	if f.Tags.Count != 3 || !slices.Equal(f.Tags.Newest, []string{"v1.10.0", "v1.2.0", "v1.0.0"}) ||
		!strings.HasPrefix(f.Tags.Describe, "v1.10.0-2-g") {
		t.Fatalf("tags: %+v", f.Tags)
	}
	// Non-merge commits: init, layout, ABC-1, ABC-2, UTF-8, XYZ-9, squash,
	// rebased, ABC-3. UTF and ISO are not ticket keys.
	wantKeys := KeyFacts{
		Key: "ABC", Source: "guessed", Commits: 9, WithKey: 3,
		Prefixes: []KeyCount{{Prefix: "ABC", Commits: 3}, {Prefix: "XYZ", Commits: 1}},
	}
	if !keysEqual(f.Keys, wantKeys) {
		t.Fatalf("keys: %+v", f.Keys)
	}
	// First parent: merge, rebased, squash, then six direct commits.
	if want := (MergeFacts{Commits: 9, Merge: 1, Squash: 1, Rebased: 1, Direct: 6, Style: "direct"}); f.Merges != want {
		t.Fatalf("merges: %+v", f.Merges)
	}
	docs := map[string]DocFact{}
	for _, d := range f.Docs {
		docs[d.Name] = d
	}
	for name, want := range map[string]DocFact{
		"files.agents":       {Name: "files.agents", Path: "AGENTS.md", Tracked: true},
		"files.architecture": {Name: "files.architecture", Path: "docs/architecture.md", Tracked: true},
		"files.pr-template":  {Name: "files.pr-template"},
		"README.md":          {Name: "README.md", Path: "README.md"},
		"CHANGELOG.md":       {Name: "CHANGELOG.md"},
	} {
		if docs[name] != want {
			t.Errorf("doc %s: %+v, want %+v", name, docs[name], want)
		}
	}
	if !slices.Equal(f.CI, []string{".github/workflows/ci.yml", "bitbucket-pipelines.yml"}) {
		t.Fatalf("ci: %v", f.CI)
	}
	if !slices.Equal(f.Scripts, []Script{
		{Name: "check", Command: "pnpm lint && pnpm test"},
		{Name: "db", Command: "run --password <redacted>"},
		{Name: "deploy", Command: "deploy --token <redacted> --api-key <redacted>"},
		{Name: "test", Command: "vitest run"},
	}) {
		t.Fatalf("scripts: %+v", f.Scripts)
	}
	wantMigrations := []MigrationDir{
		{Path: "drizzle", Entries: 3, Newest: "0072_kpi.sql"},
		{Path: "packages/db/prisma/migrations", Entries: 3, Newest: "20261206160000_files"},
	}
	if !slices.Equal(f.Migrations, wantMigrations) {
		t.Fatalf("migrations: %+v", f.Migrations)
	}
	if want := []IgnoredFolder{{Path: "plans/", Ignored: true}, {Path: "docs/", Tracked: 1}}; !slices.Equal(f.Ignored, want) {
		t.Fatalf("ignored: %+v", f.Ignored)
	}
	if !slices.Equal(f.SecretNames, []string{"certs/server.pem", "config/.env.production"}) {
		t.Fatalf("secret names: %v", f.SecretNames)
	}
	if len(f.Warnings) > 0 {
		t.Fatalf("warnings: %v", f.Warnings)
	}

	text := f.Text()
	if !slices.ContainsFunc(strings.Split(text, "\n"), func(l string) bool {
		return strings.HasPrefix(l, "  found    README.md ") && strings.HasSuffix(l, " (not tracked)")
	}) {
		t.Errorf("text lacks the untracked README.md:\n%s", text)
	}
	for _, want := range []string{
		"default branch: main (origin/HEAD -> origin/main)\n",
		"release branches: release/20261201, release/20261209-1\n",
		"tags: 3, newest v1.10.0, v1.2.0, v1.0.0\n",
		"ticket keys: ABC (guessed) in 3 of the last 9 non-merge commits (33%)\n",
		"other key prefixes: XYZ (1)\n",
		"merge style: direct (last 9 first-parent commits: 1 merge, 1 squash, 1 rebased, 6 direct)\n",
		"drizzle: 3 entries, newest 0072_kpi.sql\n",
		"plans/ ignored, 0 tracked file(s)\n",
		"docs/ not ignored, 1 tracked file(s)\n",
		"secret-looking tracked files (names only): certs/server.pem, config/.env.production\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	data, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, secretMarker) || strings.Contains(string(data), secretMarker) {
		t.Fatal("facts printed the content of a secret-looking file")
	}
	for _, secret := range []string{"abc123def", "abcdef123456", "hunter2"} {
		if strings.Contains(text, secret) || strings.Contains(string(data), secret) {
			t.Fatalf("facts printed the script secret %q", secret)
		}
	}
}

func keysEqual(a, b KeyFacts) bool {
	return a.Key == b.Key && a.Source == b.Source && a.Commits == b.Commits && a.WithKey == b.WithKey &&
		slices.Equal(a.Prefixes, b.Prefixes)
}

// TestReadFactsJiraKey counts the key the process standard records, not
// the one most commits hold, and reads only the last commits asked for.
func TestReadFactsJiraKey(t *testing.T) {
	dir := liveRepo(t)
	commitProcessValues(t, dir, map[string]string{"jira.key": "XYZ"})
	run(t, dir, "push", "-q", "origin", "main")
	f, err := ReadFacts(context.Background(), dir, DefaultFactsCommits)
	if err != nil {
		t.Fatal(err)
	}
	if f.Keys.Key != "XYZ" || f.Keys.Source != "jira.key" || f.Keys.Commits != 10 || f.Keys.WithKey != 1 {
		t.Fatalf("keys with jira.key: %+v", f.Keys)
	}
	f, err = ReadFacts(context.Background(), dir, 3)
	if err != nil {
		t.Fatal(err)
	}
	if f.Keys.Commits != 3 || f.Merges.Commits != 3 {
		t.Fatalf("last 3 commits: keys %+v merges %+v", f.Keys, f.Merges)
	}
	if _, err := ReadFacts(context.Background(), dir, 0); err == nil {
		t.Fatal("0 commits accepted")
	}
}

// TestReadFactsBareHistory reads a repository without origin, then one
// without a commit, and refuses a folder outside git.
func TestReadFactsBareHistory(t *testing.T) {
	dir := newRepo(t)
	run(t, dir, "branch", "-m", "trunk")
	f, err := ReadFacts(context.Background(), dir, DefaultFactsCommits)
	if err != nil {
		t.Fatal(err)
	}
	if f.OriginHead != "" || f.DefaultBranch != "" || f.History != "HEAD" || f.Keys.Commits != 1 || f.Keys.Key != "" {
		t.Fatalf("no origin, no main: %+v", f)
	}
	if text := f.Text(); !strings.Contains(text, "default branch: unknown") ||
		!strings.Contains(text, "ticket keys: none in the last 1 non-merge commits") {
		t.Fatalf("text:\n%s", text)
	}

	empty := filepath.Join(t.TempDir(), "empty")
	run(t, t.TempDir(), "init", "-q", "-b", "main", empty)
	f, err = ReadFacts(context.Background(), empty, DefaultFactsCommits)
	if err != nil {
		t.Fatal(err)
	}
	if f.History != "" || f.Keys.Commits != 0 || f.Merges.Commits != 0 || len(f.Scripts) != 0 {
		t.Fatalf("no commit: %+v", f)
	}
	if !strings.Contains(f.Text(), "history: none") {
		t.Fatalf("text:\n%s", f.Text())
	}

	if _, err := ReadFacts(context.Background(), t.TempDir(), DefaultFactsCommits); err == nil ||
		!strings.Contains(err.Error(), "not inside a git working tree") {
		t.Fatalf("outside git: %v", err)
	}
}

// TestReadFactsOddHistory reads a dangling origin/HEAD, a detached HEAD
// and a shallow clone.
func TestReadFactsOddHistory(t *testing.T) {
	dir := newRepo(t)
	commitAll(t, dir, "ABC-1 feat: one", nil)
	commitAll(t, dir, "ABC-2 feat: two", nil)

	// origin/HEAD at a branch never fetched is no default branch: the
	// local main is, with a warning.
	run(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/gone")
	f, err := ReadFacts(context.Background(), dir, DefaultFactsCommits)
	if err != nil {
		t.Fatal(err)
	}
	if f.OriginHead != "" || f.DefaultBranch != "main" || f.History != "main" || f.Keys.Commits != 3 ||
		len(f.Warnings) != 1 || !strings.Contains(f.Warnings[0], "origin/HEAD points at origin/gone, which does not exist") {
		t.Fatalf("dangling origin/HEAD: %+v", f)
	}
	if text := f.Text(); !strings.Contains(text, "default branch: main (no origin/HEAD; the local branch)\n") ||
		strings.Contains(text, "default branch: gone") {
		t.Fatalf("text:\n%s", text)
	}
	run(t, dir, "update-ref", "-d", "--no-deref", "refs/remotes/origin/HEAD")

	// A detached HEAD on an older commit: the history is still main's.
	run(t, dir, "checkout", "-q", "--detach", "HEAD~2")
	f, err = ReadFacts(context.Background(), dir, DefaultFactsCommits)
	if err != nil {
		t.Fatal(err)
	}
	if f.DefaultBranch != "main" || f.History != "main" || f.Keys.Commits != 3 || f.Keys.WithKey != 2 {
		t.Fatalf("detached HEAD: %+v", f)
	}
	run(t, dir, "checkout", "-q", "main")

	// A shallow clone reads what it fetched, with a warning.
	shallow := filepath.Join(t.TempDir(), "shallow")
	run(t, dir, "clone", "-q", "--depth", "2", "file://"+dir, shallow)
	f, err = ReadFacts(context.Background(), shallow, DefaultFactsCommits)
	if err != nil {
		t.Fatal(err)
	}
	if f.OriginHead != "origin/main" || f.Keys.Commits != 2 ||
		!slices.ContainsFunc(f.Warnings, func(w string) bool { return strings.HasPrefix(w, "shallow clone:") }) {
		t.Fatalf("shallow clone: %+v", f)
	}
}

// TestReadFactsAmendedIsDirect counts an amended commit, whose commit time
// differs from its author time, as direct: only another committer means a
// rebase merge.
func TestReadFactsAmendedIsDirect(t *testing.T) {
	dir := newRepo(t)
	commitAll(t, dir, "feat: one", nil)
	run(t, dir, "commit", "-q", "--amend", "--allow-empty", "--no-edit", "--date", "2020-01-02T03:04:05")
	if author, committer := run(t, dir, "log", "-1", "--format=%at"), run(t, dir, "log", "-1", "--format=%ct"); author == committer {
		t.Fatal("amend kept the commit time")
	}
	run(t, dir, "commit", "-q", "--allow-empty", "--author", "GitHub <noreply@github.com>", "-m", "feat: rebase merged")
	f, err := ReadFacts(context.Background(), dir, DefaultFactsCommits)
	if err != nil {
		t.Fatal(err)
	}
	if want := (MergeFacts{Commits: 3, Rebased: 1, Direct: 2, Style: "direct"}); f.Merges != want {
		t.Fatalf("merges: %+v", f.Merges)
	}
}

// TestReadFactsBadPackageJSON warns and goes on.
func TestReadFactsBadPackageJSON(t *testing.T) {
	dir := newRepo(t)
	commitAll(t, dir, "chore: broken", map[string]string{"package.json": "{"})
	f, err := ReadFacts(context.Background(), dir, DefaultFactsCommits)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Warnings) != 1 || !strings.HasPrefix(f.Warnings[0], "package.json: ") || len(f.Scripts) != 0 {
		t.Fatalf("warnings %v scripts %v", f.Warnings, f.Scripts)
	}
}

func TestSecretName(t *testing.T) {
	for name, want := range map[string]bool{
		".env": true, ".env.production": true, ".env.local": true, "id_rsa": true, "id_ed25519.pub": false,
		"server.key": true, "cert.pem": true, "store.jks": true, "terraform.tfstate": true, ".npmrc": true,
		"credentials.json": true, "client-secret.json": true, "secrets.yaml": true, "service-account-prod.json": true,
		".env.example": false, ".env.sample": false, "secrets.yaml.template": false,
		"secret-box.ts": false, "credentials.go": false, "README.md": false, "keys.md": false,
	} {
		if got := secretName(name); got != want {
			t.Errorf("secretName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestBranchPrefix(t *testing.T) {
	for name, want := range map[string]string{
		"feat/ABC-1-x": "feat/", "release/M1": "release/", "GCD-19-ai-agent": "GCD-", "AI-Chatbot": "",
		"main": "", "Update-Conversations-Page": "",
	} {
		if got := branchPrefix(name); got != want {
			t.Errorf("branchPrefix(%q) = %q, want %q", name, got, want)
		}
	}
}
