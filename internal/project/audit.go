package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/redact"
)

// DefaultFactsCommits is how many recent commits ReadFacts reads for the
// ticket key share and the merge style.
const DefaultFactsCommits = 100

// Facts is what a git repository shows about how its team works, read
// from git and the file names alone: it spawns nothing and writes
// nothing. History facts read History, the default branch; file facts
// read the checkout.
type Facts struct {
	Root    string `json:"root"`
	Project string `json:"project,omitempty"`
	// OriginHead is the branch origin/HEAD points at, such as
	// origin/master, "" when origin has no HEAD.
	OriginHead string `json:"originHead,omitempty"`
	// DefaultBranch is origin/HEAD's branch, else a local main or master.
	DefaultBranch string `json:"defaultBranch,omitempty"`
	// History is the ref the history facts read: origin/HEAD's branch,
	// else the default branch, else HEAD; "" in a repository without
	// commits.
	History         string          `json:"history,omitempty"`
	Branches        []BranchGroup   `json:"branches"`
	ReleaseBranches []string        `json:"releaseBranches"`
	Tags            TagFacts        `json:"tags"`
	Keys            KeyFacts        `json:"keys"`
	Merges          MergeFacts      `json:"merges"`
	Docs            []DocFact       `json:"docs"`
	CI              []string        `json:"ci"`
	Scripts         []Script        `json:"scripts"`
	Migrations      []MigrationDir  `json:"migrations"`
	Ignored         []IgnoredFolder `json:"ignored"`
	// SecretNames are the tracked files whose names look like they hold a
	// secret. Only the names are read, never the contents.
	SecretNames []string `json:"secretNames"`
	// Warnings are facts that could not be read, such as a package.json
	// that is not valid JSON.
	Warnings []string `json:"warnings,omitempty"`
	// Base is the base branch as the kit read it after fetching: the
	// commit the history facts describe.
	Base *Freshness `json:"base,omitempty"`
}

// BranchGroup is the local and remote branches that share a prefix: the
// part up to the first slash, such as feat/, or a ticket key, such as
// ABC-. Prefix "" holds the branches with neither.
type BranchGroup struct {
	Prefix   string   `json:"prefix"`
	Branches []string `json:"branches"`
}

// TagFacts are the repository's tags, newest version first.
type TagFacts struct {
	Count  int      `json:"count"`
	Newest []string `json:"newest"`
	// Describe is git describe --tags of the history ref, "" without a
	// reachable tag.
	Describe string `json:"describe,omitempty"`
}

// KeyFacts is the share of recent non-merge commits whose message holds a
// ticket key.
type KeyFacts struct {
	// Key is the ticket key prefix counted, such as ABC: jira.key of the
	// committed process standard, else the prefix most commits hold.
	Key string `json:"key,omitempty"`
	// Source is "jira.key" or "guessed", "" when no commit holds a key.
	Source  string `json:"source,omitempty"`
	Commits int    `json:"commits"`
	WithKey int    `json:"withKey"`
	// Prefixes counts the commits holding each key prefix seen, most
	// first.
	Prefixes []KeyCount `json:"prefixes"`
}

// KeyCount is how many commits hold a key with Prefix.
type KeyCount struct {
	Prefix  string `json:"prefix"`
	Commits int    `json:"commits"`
}

// MergeFacts sorts the recent first-parent commits of the history ref by
// how they landed.
type MergeFacts struct {
	Commits int `json:"commits"`
	// Merge commits have two parents or more.
	Merge int `json:"merge"`
	// Squash commits have one parent and a pull request number in the
	// subject, such as "(#12)" or "(pull request #12)".
	Squash int `json:"squash"`
	// Rebased commits have one parent and a committer name or email that
	// differs from the author's, as a forge's rebase merge leaves. An
	// amended or locally rebased commit keeps its committer, so it counts
	// as direct.
	Rebased int `json:"rebased"`
	// Direct commits are the rest.
	Direct int `json:"direct"`
	// Style is the largest kind: merge, squash, rebase or direct.
	Style string `json:"style,omitempty"`
}

// DocFact is one usual doc: a checklist file item, a handbook file or a
// root doc such as README.md.
type DocFact struct {
	Name string `json:"name"`
	// Path is where it was found in the checkout, "" when it was not.
	Path    string `json:"path,omitempty"`
	Tracked bool   `json:"tracked"`
}

// Script is one script of the root package.json.
type Script struct {
	Name    string `json:"name"`
	Command string `json:"command"`
}

// MigrationDir is a tracked folder of database migrations.
type MigrationDir struct {
	Path    string `json:"path"`
	Entries int    `json:"entries"`
	// Newest is the last entry by name among those starting with a digit,
	// such as a timestamp or a sequence number; "" when none does.
	Newest string `json:"newest,omitempty"`
}

// IgnoredFolder says whether git ignores a folder, and how many files in
// it are tracked all the same.
type IgnoredFolder struct {
	Path    string `json:"path"`
	Ignored bool   `json:"ignored"`
	Tracked int    `json:"tracked"`
}

// factsDocs are the root docs a repository usually keeps besides the
// checklist's files.
var factsDocs = []string{"README.md", "CONTRIBUTING.md", "CHANGELOG.md", "WORKFLOW.md", "SECURITY.md", "CLAUDE.md"}

// ciFiles are the patterns of CI configuration files.
var ciFiles = []string{
	".github/workflows/*", ".gitlab-ci.yml", "bitbucket-pipelines.yml", ".circleci/config.yml", "Jenkinsfile",
	"azure-pipelines.yml", ".travis.yml", ".drone.yml", ".buildkite/*", ".woodpecker.yml", ".woodpecker/*", "appveyor.yml",
}

// migrationFolders are folder names that hold migrations.
var migrationFolders = []string{"migrations", "migration", "migrate", "drizzle"}

// ignoredFolders are the folders whose ignore rules decide whether the
// kit's plans and docs may be committed.
var ignoredFolders = []string{"plans/", "docs/"}

// ticketKeyRe finds ticket keys such as ABC-12 in a commit message.
var ticketKeyRe = regexp.MustCompile(`\b([A-Z][A-Z0-9_]{1,9})-[0-9]+\b`)

// notTicketKeys are prefixes of KEY-n words that name a standard or a
// version, not a ticket.
var notTicketKeys = []string{"AES", "CVE", "ECMA", "ES", "GPT", "HTTP", "IPV", "ISO", "MD", "PEP", "RFC", "RSA", "SHA", "SSL", "TLS", "UTF", "WCAG"}

// branchKeyRe matches a branch named after a ticket key, such as ABC-12-x.
var branchKeyRe = regexp.MustCompile(`^([A-Z][A-Z0-9_]{1,9}-)[0-9]+`)

// squashRe matches the pull request number a squash merge leaves in the
// subject: GitHub's "(#12)" and Bitbucket's "(pull request #12)".
var squashRe = regexp.MustCompile(`(?i)(\(#[0-9]+\)|pull request #[0-9]+)`)

// ReadFacts reads the facts of the git repository holding dir. commits
// bounds the recent commits read for the key share and the merge style.
// It reads file names only, plus the committed process standard and root
// package.json, and never a file whose name looks like a secret.
func ReadFacts(ctx context.Context, dir string, commits int) (Facts, error) {
	return readFacts(ctx, dir, commits, nil)
}

// readFacts is ReadFacts with the base read already, nil to fetch and
// read it here.
func readFacts(ctx context.Context, dir string, commits int, fresh *Freshness) (Facts, error) {
	if commits <= 0 {
		return Facts{}, fmt.Errorf("commits must be at least 1, got %d", commits)
	}
	root, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return Facts{}, fmt.Errorf("%s is not inside a git working tree: %w", dir, err)
	}
	f := Facts{Root: root}
	values, err := CommittedProcess(ctx, root)
	if err != nil {
		f.Warnings = append(f.Warnings, fmt.Sprintf("process standard: %v; jira.key and recorded paths are not used", err))
		values = map[string]string{}
	}
	if fresh == nil {
		r := Refresh(ctx, root, values)
		fresh = &r
	}
	f.Base = fresh
	tracked, err := trackedFiles(ctx, root)
	if err != nil {
		return f, err
	}
	steps := []func() error{
		func() error { return f.readBranches(ctx) },
		func() error { return f.readTags(ctx) },
		func() error { return f.readKeys(ctx, commits, strings.TrimSpace(values["jira.key"])) },
		func() error { return f.readMerges(ctx, commits) },
		func() error { return f.readDocs(values, tracked) },
		func() error { return f.readScripts(ctx) },
		func() error { return f.readIgnored(ctx, tracked) },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return f, err
		}
	}
	f.CI = matchTracked(tracked, ciFiles)
	f.Migrations = migrationDirs(tracked)
	f.SecretNames = secretNames(tracked)
	return f, nil
}

// trackedFiles lists the files in the index of root.
func trackedFiles(ctx context.Context, root string) ([]string, error) {
	out, err := git(ctx, root, "ls-files", "-z")
	if err != nil {
		return nil, err
	}
	var files []string
	for p := range strings.SplitSeq(out, "\x00") {
		if p != "" {
			files = append(files, p)
		}
	}
	return files, nil
}

// readBranches reads origin/HEAD, the default branch, the history ref and
// the branches grouped by prefix.
func (f *Facts) readBranches(ctx context.Context) error {
	if head, err := git(ctx, f.Root, "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD"); err == nil {
		// origin/HEAD may point at a branch that was never fetched or was
		// deleted: such a branch is no default branch.
		if _, err := git(ctx, f.Root, "rev-parse", "--verify", "-q", "refs/remotes/origin/HEAD^{commit}"); err == nil {
			f.OriginHead = head
			f.DefaultBranch = strings.TrimPrefix(head, "origin/")
		} else {
			f.Warnings = append(f.Warnings, fmt.Sprintf("origin/HEAD points at %s, which does not exist; fix it with git remote set-head origin -a", head))
		}
	}
	if shallow, err := git(ctx, f.Root, "rev-parse", "--is-shallow-repository"); err == nil && shallow == "true" {
		f.Warnings = append(f.Warnings, "shallow clone: the key share, merge style and tags read only the fetched history")
	}
	out, err := git(ctx, f.Root, "for-each-ref", "--format=%(refname)", "refs/heads", "refs/remotes")
	if err != nil {
		return err
	}
	var names, local []string
	for ref := range strings.Lines(out) {
		ref = strings.TrimSpace(ref)
		name, isLocal := strings.CutPrefix(ref, "refs/heads/")
		if !isLocal {
			_, name, _ = strings.Cut(strings.TrimPrefix(ref, "refs/remotes/"), "/")
			if name == "HEAD" || name == "" {
				continue
			}
		} else {
			local = append(local, name)
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if f.DefaultBranch == "" {
		for _, b := range []string{"main", "master"} {
			if slices.Contains(local, b) {
				f.DefaultBranch = b
				break
			}
		}
	}
	fresh := ""
	if f.Base != nil {
		fresh = f.Base.Ref
	}
	for _, ref := range []string{fresh, f.OriginHead, f.DefaultBranch, "HEAD"} {
		if ref == "" {
			continue
		}
		if _, err := git(ctx, f.Root, "rev-parse", "--verify", "-q", ref+"^{commit}"); err == nil {
			f.History = ref
			break
		}
	}
	slices.Sort(names)
	groups := map[string][]string{}
	f.ReleaseBranches = []string{}
	for _, n := range names {
		p := branchPrefix(n)
		groups[p] = append(groups[p], n)
		if p == "release/" {
			f.ReleaseBranches = append(f.ReleaseBranches, n)
		}
	}
	f.Branches = []BranchGroup{}
	for p, list := range groups {
		f.Branches = append(f.Branches, BranchGroup{Prefix: p, Branches: list})
	}
	slices.SortFunc(f.Branches, func(a, b BranchGroup) int {
		if c := len(b.Branches) - len(a.Branches); c != 0 {
			return c
		}
		return strings.Compare(a.Prefix, b.Prefix)
	})
	return nil
}

// branchPrefix is the group of branch name: the part up to the first
// slash, else its ticket key prefix, else "".
func branchPrefix(name string) string {
	if before, _, ok := strings.Cut(name, "/"); ok {
		return before + "/"
	}
	if m := branchKeyRe.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	return ""
}

// readTags counts the tags, keeps the five newest by version and
// describes the history ref.
func (f *Facts) readTags(ctx context.Context) error {
	out, err := git(ctx, f.Root, "tag", "--list", "--sort=-v:refname")
	if err != nil {
		return err
	}
	f.Tags.Newest = []string{}
	for t := range strings.Lines(out) {
		f.Tags.Count++
		if len(f.Tags.Newest) < 5 {
			f.Tags.Newest = append(f.Tags.Newest, strings.TrimSpace(t))
		}
	}
	if f.Tags.Count > 0 && f.History != "" {
		f.Tags.Describe, _ = git(ctx, f.Root, "describe", "--tags", f.History) // no reachable tag: none
	}
	return nil
}

// readKeys counts the recent non-merge commits that hold a ticket key:
// key when the process standard records one, else the prefix most of them
// hold.
func (f *Facts) readKeys(ctx context.Context, commits int, key string) error {
	f.Keys.Prefixes = []KeyCount{}
	if f.History == "" {
		return nil
	}
	out, err := git(ctx, f.Root, "log", "--no-merges", "-n", strconv.Itoa(commits), "--format=%B%x1e", f.History, "--")
	if err != nil {
		return err
	}
	counts := map[string]int{}
	var prefixed [][]string
	for msg := range strings.SplitSeq(out, "\x1e") {
		if strings.TrimSpace(msg) == "" {
			continue
		}
		f.Keys.Commits++
		var seen []string
		for _, m := range ticketKeyRe.FindAllStringSubmatch(msg, -1) {
			if !slices.Contains(notTicketKeys, m[1]) && !slices.Contains(seen, m[1]) {
				seen = append(seen, m[1])
				counts[m[1]]++
			}
		}
		prefixed = append(prefixed, seen)
	}
	for p, n := range counts {
		f.Keys.Prefixes = append(f.Keys.Prefixes, KeyCount{Prefix: p, Commits: n})
	}
	slices.SortFunc(f.Keys.Prefixes, func(a, b KeyCount) int {
		if c := b.Commits - a.Commits; c != 0 {
			return c
		}
		return strings.Compare(a.Prefix, b.Prefix)
	})
	switch {
	case key != "":
		f.Keys.Key, f.Keys.Source = key, "jira.key"
	case len(f.Keys.Prefixes) > 0:
		f.Keys.Key, f.Keys.Source = f.Keys.Prefixes[0].Prefix, "guessed"
	default:
		return nil
	}
	for _, seen := range prefixed {
		if slices.Contains(seen, f.Keys.Key) {
			f.Keys.WithKey++
		}
	}
	return nil
}

// readMerges sorts the recent first-parent commits of the history ref by
// how they landed.
func (f *Facts) readMerges(ctx context.Context, commits int) error {
	if f.History == "" {
		return nil
	}
	out, err := git(ctx, f.Root, "log", "--first-parent", "-n", strconv.Itoa(commits),
		"--format=%P%x1f%an%x1f%ae%x1f%cn%x1f%ce%x1f%s%x1e", f.History, "--")
	if err != nil {
		return err
	}
	m := &f.Merges
	for rec := range strings.SplitSeq(out, "\x1e") {
		fields := strings.Split(strings.TrimLeft(rec, "\n"), "\x1f")
		if len(fields) != 6 {
			continue
		}
		m.Commits++
		switch {
		case len(strings.Fields(fields[0])) > 1:
			m.Merge++
		case squashRe.MatchString(fields[5]):
			m.Squash++
		case fields[1] != fields[3] || fields[2] != fields[4]:
			m.Rebased++
		default:
			m.Direct++
		}
	}
	best := 0
	for _, k := range []struct {
		style string
		n     int
	}{{"merge", m.Merge}, {"squash", m.Squash}, {"rebase", m.Rebased}, {"direct", m.Direct}} {
		if k.n > best {
			best, m.Style = k.n, k.style
		}
	}
	return nil
}

// readDocs looks for each checklist file item, each handbook file every
// team keeps and the usual root docs, the way handbook apply finds them.
func (f *Facts) readDocs(values map[string]string, tracked []string) error {
	var docs []HandbookDoc
	for _, it := range Checklist {
		if it.Kind == KindFile {
			docs = append(docs, HandbookDoc{Path: it.Paths[0], Item: it.Key})
		}
	}
	for _, d := range HandbookLayout {
		if d.Item == "" {
			docs = append(docs, d)
		}
	}
	for _, p := range factsDocs {
		docs = append(docs, HandbookDoc{Path: p})
	}
	f.Docs = []DocFact{}
	for _, d := range docs {
		where, found, err := findDoc(f.Root, d, values)
		if err != nil {
			return err
		}
		fact := DocFact{Name: d.Path}
		if d.Item != "" {
			fact.Name = d.Item
		}
		if found {
			fact.Path, fact.Tracked = where, len(underPath(tracked, where)) > 0
		}
		f.Docs = append(f.Docs, fact)
	}
	return nil
}

// underPath returns the tracked files that are rel or inside folder rel.
func underPath(tracked []string, rel string) []string {
	rel = strings.TrimSuffix(rel, "/")
	var out []string
	for _, p := range tracked {
		if p == rel || strings.HasPrefix(p, rel+"/") {
			out = append(out, p)
		}
	}
	return out
}

// readScripts reads the scripts of the root package.json committed at
// HEAD, secrets in a command redacted.
func (f *Facts) readScripts(ctx context.Context) error {
	f.Scripts = []Script{}
	if _, err := git(ctx, f.Root, "rev-parse", "--verify", "-q", "HEAD"); err != nil {
		return nil
	}
	data, ok, err := committedFile(ctx, f.Root, "package.json")
	if err != nil || !ok {
		return err
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		f.Warnings = append(f.Warnings, fmt.Sprintf("package.json: %v", err))
		return nil
	}
	for name, cmd := range pkg.Scripts {
		f.Scripts = append(f.Scripts, Script{Name: name, Command: redact.Secrets(cmd)})
	}
	slices.SortFunc(f.Scripts, func(a, b Script) int { return strings.Compare(a.Name, b.Name) })
	return nil
}

// readIgnored asks git whether it ignores plans/ and docs/.
func (f *Facts) readIgnored(ctx context.Context, tracked []string) error {
	for _, dir := range ignoredFolders {
		ignored, err := gitIgnores(ctx, f.Root, dir)
		if err != nil {
			return err
		}
		f.Ignored = append(f.Ignored, IgnoredFolder{Path: dir, Ignored: ignored, Tracked: len(underPath(tracked, dir))})
	}
	return nil
}

// gitIgnores reports whether git ignores rel in root.
func gitIgnores(ctx context.Context, root, rel string) (bool, error) {
	err := exec.CommandContext(ctx, "git", "-C", root, "check-ignore", "-q", "--", rel).Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, nil
	}
	return false, fmt.Errorf("git check-ignore %s: %w", rel, err)
}

// matchTracked returns the tracked files matching one of patterns.
func matchTracked(tracked, patterns []string) []string {
	out := []string{}
	for _, p := range tracked {
		if slices.ContainsFunc(patterns, func(pat string) bool { ok, _ := path.Match(pat, p); return ok }) {
			out = append(out, p)
		}
	}
	return out
}

// migrationDirs finds the tracked migration folders: the shallowest
// folder of each tracked path named like migrations, outside vendored
// code, with its entries and the newest one by name.
func migrationDirs(tracked []string) []MigrationDir {
	entries := map[string]map[string]struct{}{}
	for _, p := range tracked {
		segs := strings.Split(p, "/")
		for i, s := range segs[:len(segs)-1] {
			if s == "node_modules" || s == "vendor" {
				break
			}
			if slices.Contains(migrationFolders, s) {
				dir := strings.Join(segs[:i+1], "/")
				if entries[dir] == nil {
					entries[dir] = map[string]struct{}{}
				}
				entries[dir][segs[i+1]] = struct{}{}
				break
			}
		}
	}
	out := []MigrationDir{}
	for dir, list := range entries {
		m := MigrationDir{Path: dir, Entries: len(list)}
		for e := range list {
			if e[0] >= '0' && e[0] <= '9' && e > m.Newest {
				m.Newest = e
			}
		}
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b MigrationDir) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// secretNames returns the tracked files whose names look like they hold a
// secret. Templates such as .env.example are left out.
func secretNames(tracked []string) []string {
	out := []string{}
	for _, p := range tracked {
		if secretName(path.Base(p)) {
			out = append(out, p)
		}
	}
	return out
}

// secretExts are extensions of key, certificate and keystore files.
var secretExts = []string{".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".p8", ".kdbx", ".tfstate", ".tfvars", ".ovpn"}

// secretFiles are names of files that usually hold credentials.
var secretFiles = []string{
	".env", ".npmrc", ".pypirc", ".netrc", ".git-credentials", ".htpasswd", "htpasswd",
	"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "credentials", "credentials.json",
}

// secretTemplates are suffixes of a committed template of a secret file.
var secretTemplates = []string{".example", ".sample", ".template", ".dist", ".defaults"}

// secretName reports whether a file name looks like it holds a secret.
func secretName(name string) bool {
	lower := strings.ToLower(name)
	if slices.ContainsFunc(secretTemplates, func(s string) bool { return strings.HasSuffix(lower, s) }) {
		return false
	}
	switch {
	case slices.Contains(secretFiles, lower), strings.HasPrefix(lower, ".env."):
		return true
	case slices.Contains(secretExts, path.Ext(lower)):
		return true
	}
	stem, ext := strings.TrimSuffix(lower, path.Ext(lower)), path.Ext(lower)
	if !slices.Contains([]string{"", ".json", ".yaml", ".yml", ".env", ".txt", ".ini", ".toml", ".xml", ".conf", ".properties"}, ext) {
		return false
	}
	return strings.Contains(stem, "secret") || strings.Contains(stem, "credential") || strings.HasPrefix(stem, "service-account")
}

// Text is the facts as plain text, one fact per line or block.
func (f Facts) Text() string {
	var b strings.Builder
	if f.Project != "" {
		fmt.Fprintf(&b, "facts of %s (%s)\n", f.Project, f.Root)
	} else {
		fmt.Fprintf(&b, "facts of %s\n", f.Root)
	}
	switch {
	case f.OriginHead != "":
		fmt.Fprintf(&b, "default branch: %s (origin/HEAD -> %s)\n", f.DefaultBranch, f.OriginHead)
	case f.DefaultBranch != "":
		fmt.Fprintf(&b, "default branch: %s (no origin/HEAD; the local branch)\n", f.DefaultBranch)
	default:
		b.WriteString("default branch: unknown (no origin/HEAD, no main or master)\n")
	}
	if f.History == "" {
		b.WriteString("history: none, the repository has no commit\n")
	} else {
		fmt.Fprintf(&b, "history read from: %s\n", f.History)
	}
	if f.Base != nil {
		fmt.Fprintf(&b, "base: %s\n", f.Base.Line())
		if f.Base.Head != "" && f.Base.Commit != "" {
			head := "the same commit"
			if f.Base.Head != f.Base.Commit {
				head = "a different commit: read the base at " + shortSHA(f.Base.Commit) + ", such as with git show " + shortSHA(f.Base.Commit) + ":<path>"
			}
			fmt.Fprintf(&b, "checkout: HEAD %s, %s\n", shortSHA(f.Base.Head), head)
		}
		for _, w := range f.Base.Warnings(f.Root, time.Now()) {
			fmt.Fprintln(&b, w)
		}
	}
	f.writeBranches(&b)
	f.writeHistory(&b)
	f.writeFiles(&b)
	for _, w := range f.Warnings {
		fmt.Fprintf(&b, "warning: %s\n", w)
	}
	return b.String()
}

func (f Facts) writeBranches(b *strings.Builder) {
	total := 0
	for _, g := range f.Branches {
		total += len(g.Branches)
	}
	fmt.Fprintf(b, "branches: %d in %d group(s)\n", total, len(f.Branches))
	w := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	for _, g := range f.Branches {
		p := g.Prefix
		if p == "" {
			p = "(no prefix)"
		}
		fmt.Fprintf(w, "  %s\t%d\t%s\n", p, len(g.Branches), listSome(g.Branches, 6))
	}
	_ = w.Flush() // writes to a strings.Builder
	fmt.Fprintf(b, "release branches: %s\n", listOrNone(f.ReleaseBranches))
	if f.Tags.Count == 0 {
		b.WriteString("tags: none\n")
	} else {
		fmt.Fprintf(b, "tags: %d, newest %s\n", f.Tags.Count, strings.Join(f.Tags.Newest, ", "))
		describe := f.Tags.Describe
		if describe == "" {
			describe = "no tag reachable"
		}
		fmt.Fprintf(b, "describe %s: %s\n", f.History, describe)
	}
}

func (f Facts) writeHistory(b *strings.Builder) {
	k := f.Keys
	switch {
	case k.Commits == 0:
		b.WriteString("ticket keys: no commit to read\n")
	case k.Key == "":
		fmt.Fprintf(b, "ticket keys: none in the last %d non-merge commits\n", k.Commits)
	default:
		fmt.Fprintf(b, "ticket keys: %s (%s) in %d of the last %d non-merge commits (%d%%)\n",
			k.Key, k.Source, k.WithKey, k.Commits, k.WithKey*100/k.Commits)
	}
	var others []string
	for _, p := range k.Prefixes {
		if p.Prefix != k.Key {
			others = append(others, fmt.Sprintf("%s (%d)", p.Prefix, p.Commits))
		}
	}
	if len(others) > 0 {
		fmt.Fprintf(b, "other key prefixes: %s\n", strings.Join(others, ", "))
	}
	m := f.Merges
	if m.Commits > 0 {
		fmt.Fprintf(b, "merge style: %s (last %d first-parent commits: %d merge, %d squash, %d rebased, %d direct)\n",
			m.Style, m.Commits, m.Merge, m.Squash, m.Rebased, m.Direct)
	}
}

func (f Facts) writeFiles(b *strings.Builder) {
	b.WriteString("docs:\n")
	width := 0
	for _, d := range f.Docs {
		width = max(width, len(d.Name))
	}
	for _, d := range f.Docs {
		at := d.Path
		if at == d.Name {
			at = ""
		}
		if d.Path != "" && !d.Tracked {
			at = strings.TrimSpace(at + " (not tracked)")
		}
		state := "found"
		if d.Path == "" {
			state = "missing"
		}
		line := fmt.Sprintf("  %-7s  %-*s  %s", state, width, d.Name, at)
		b.WriteString(strings.TrimRight(line, " ") + "\n")
	}
	fmt.Fprintf(b, "ci: %s\n", listOrNone(f.CI))
	if len(f.Scripts) == 0 {
		b.WriteString("package.json scripts: none\n")
	} else {
		b.WriteString("package.json scripts:\n")
		for _, s := range f.Scripts {
			fmt.Fprintf(b, "  %s: %s\n", s.Name, s.Command)
		}
	}
	if len(f.Migrations) == 0 {
		b.WriteString("migrations: none\n")
	} else {
		b.WriteString("migrations:\n")
		for _, m := range f.Migrations {
			newest := m.Newest
			if newest == "" {
				newest = "unknown (no entry starts with a digit)"
			}
			fmt.Fprintf(b, "  %s: %d entries, newest %s\n", m.Path, m.Entries, newest)
		}
	}
	for _, d := range f.Ignored {
		state := "not ignored"
		if d.Ignored {
			state = "ignored"
		}
		fmt.Fprintf(b, "%s %s, %d tracked file(s)\n", d.Path, state, d.Tracked)
	}
	fmt.Fprintf(b, "secret-looking tracked files (names only): %s\n", listOrNone(f.SecretNames))
}

// listSome joins up to n items and counts the rest.
func listSome(items []string, n int) string {
	if len(items) <= n {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(items[:n], ", "), len(items)-n)
}

// listOrNone joins items, "none" when there are none.
func listOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}
