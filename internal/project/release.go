package project

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/fsutil"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/skill"
)

// The backlog and the changelog are files every request touches, so on a
// live project only the kit writes them, at its commit points: request
// sync and release notes. Branches that run side by side then never
// conflict over a line each added at the end of the same table.

// releaseNotesKey is the process value naming who writes a live project's
// changelog: releaseNotesKit, the default, or the command of the
// repository's own release tool, which release notes then hands the lines
// to without editing any file.
const (
	releaseNotesKey = "release.notes"
	releaseNotesKit = "kit"
)

// changelogSection is the heading of a request card's changelog line.
const changelogSection = "Changelog line"

var (
	// releaseVersion is a version release notes takes, such as v1.3.0.
	releaseVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]{0,39}$`)
	// spaceBeforePunct is a space left before punctuation or a closing
	// bracket once a ticket key is taken out of a line, and spaceAfterOpen
	// one left after an opening bracket.
	spaceBeforePunct = regexp.MustCompile(`\s+([.,;:!?)\]])`)
	spaceAfterOpen   = regexp.MustCompile(`([(\[])\s+`)
	// emptyBrackets are brackets left empty once their keys are out.
	emptyBrackets = regexp.MustCompile(`\(\s*\)|\[\s*\]`)
	// anyTicketKey is the shape of a Jira ticket key of any project, such
	// as PROJ-77.
	anyTicketKey = regexp.MustCompile(`\b[A-Z][A-Z0-9_]{1,9}-[0-9]+\b`)
	// markdownLink is a markdown link, its text and its target.
	markdownLink = regexp.MustCompile(`\[([^\]]*)\]\(([^)\s]*)\)`)
	// bareURL is a web address written out in a line.
	bareURL = regexp.MustCompile(`<?\bhttps?://[^\s<>()\[\]]+>?`)
)

// keyLikeNames are the first parts of well-known names shaped like a
// ticket key, such as SHA-256 or UTF-8, which a changelog line keeps.
var keyLikeNames = []string{"AES", "CVE", "CWE", "ISO", "MD", "RFC", "SHA", "UTF"}

// releasedText is the decision release notes records for a release of n
// requests; each request records its release itself.
func releasedText(version, date string, n int) string {
	return fmt.Sprintf("released %s dated %s: %d request(s)", version, date, n)
}

// validVersion reports whether v is a version release notes takes.
func validVersion(v string) bool {
	return releaseVersion.MatchString(v) && strings.ContainsAny(v, "0123456789")
}

// normVersion is v as release notes compares versions: v1.3.0, V1.3.0 and
// 1.3.0 are one version.
func normVersion(v string) string { return strings.TrimPrefix(strings.ToLower(v), "v") }

// releases maps the key of each request a release notes run released to
// its version and date, as "v1.3.0 (2026-12-12)".
func releases(rec Record) map[string]string {
	out := map[string]string{}
	for _, q := range rec.Requests {
		if q.Release != nil {
			out[q.Key] = q.Release.Version + " (" + q.Release.Date + ")"
		}
	}
	return out
}

// checkRequestRelease checks the release a request records: only a
// released request has one, with a version release notes takes and a day.
func checkRequestRelease(q Request) error {
	r := q.Release
	switch {
	case r == nil:
		return nil
	case q.Status != RequestReleased:
		return fmt.Errorf("request %s is %s but records release %s", q.Key, q.Status, clip(r.Version, 40))
	case !validVersion(r.Version):
		return fmt.Errorf("request %s has release version %q: want one version such as v1.3.0", q.Key, clip(r.Version, 40))
	}
	if _, err := time.Parse(time.DateOnly, r.Date); err != nil {
		return fmt.Errorf("request %s has release day %q: want a day such as 2026-12-12", q.Key, clip(r.Date, 20))
	}
	return nil
}

// compareKeys orders ticket keys by project key, then by number, so GCD-9
// comes before GCD-10.
func compareKeys(a, b string) int {
	pa, na, _ := strings.Cut(a, "-")
	pb, nb, _ := strings.Cut(b, "-")
	if c := strings.Compare(pa, pb); c != 0 {
		return c
	}
	ia, erra := strconv.Atoi(na)
	ib, errb := strconv.Atoi(nb)
	if erra != nil || errb != nil {
		return strings.Compare(na, nb)
	}
	return cmp.Compare(ia, ib)
}

// sortedRequests is reqs sorted by key.
func sortedRequests(reqs []Request) []Request {
	out := slices.Clone(reqs)
	slices.SortFunc(out, func(a, b Request) int { return compareKeys(a.Key, b.Key) })
	return out
}

// kitFilePath is where the kit writes kit-written file item it, from the
// process values: the path recorded for it when it is a plain one, else
// its usual path.
func kitFilePath(it ProcessItem, values map[string]string) string {
	if v := strings.TrimSpace(values[it.Key]); safeRecordedPath(it, v) {
		return v
	}
	return it.Paths[0]
}

// ChangelogPath is where the kit writes the changelog of a live project
// whose committed process standard records values: the recorded path, else
// the usual one. A recorded path the process standard refuses, such as
// one that is not a markdown file or that names a file the kit writes for
// another purpose, is refused.
func ChangelogPath(values map[string]string) (string, error) {
	it, _ := ProcessItemByKey("files.changelog")
	v := firstOf(strings.TrimSpace(values[it.Key]), it.Paths[0])
	layout, err := requestLayout(values)
	if err != nil {
		return "", err
	}
	reason := fmt.Sprintf("%s %q is in a folder the kit keeps runners out of, or is no plain path", it.Key, clip(v, 80))
	if err := checkProcessValue(it, v); err != nil {
		reason = err.Error()
	} else if err := checkChangelogPath(it, v, layout); err != nil {
		reason = err.Error()
	} else if plainRecordedPath(v) {
		return v, nil
	}
	return "", fmt.Errorf("%s: release notes writes no such changelog; on a branch, record a markdown file such as %s with: hrk project process set %s=%s, then retry",
		reason, it.Paths[0], it.Key, it.Paths[0])
}

// ReleaseTool returns the command of the repository's own release tool
// that the process value release.notes records, "" when the kit writes
// the changelog.
func ReleaseTool(values map[string]string) string {
	v := strings.TrimSpace(values[releaseNotesKey])
	if v == "" || strings.EqualFold(v, releaseNotesKit) {
		return ""
	}
	return v
}

// RequestsSynced is what SyncRequests committed.
type RequestsSynced struct {
	// Cards are the cards committed, relative to the repository root, and
	// Copied lists the paths copied from request runners' drafts.
	Cards, Copied []string
	// Reused names cards that stayed at their existing path.
	Reused []string
	// Skipped says, one line each, which cards sync left out and why.
	Skipped []string
	// Commit is the new commit, "" when everything was up to date.
	Commit string
}

// SyncRequests commits, on the current branch of live project name, the
// cards of the requests that get no code, those in backlog or rejected,
// with the rendered records, the backlog among them. A card already in the
// checkout is committed as it is; else the draft its request runner wrote
// in its out folder is copied first. Every card must name its request and
// hold no secret or contact details. It refuses while such a request has
// no card and no draft, on the base branch, on a detached HEAD and while
// the checkout is busy, and then writes nothing.
func SyncRequests(ctx context.Context, s *state.Store, name string) (RequestsSynced, error) {
	p, rec, err := liveRepository(ctx, s, name)
	if err != nil {
		return RequestsSynced{}, err
	}
	unlock, err := s.LockProject(name, "checkout")
	if err != nil {
		return RequestsSynced{}, err
	}
	defer unlock()
	if err := checkCheckout(ctx, s, p); err != nil {
		return RequestsSynced{}, err
	}
	if err := checkLiveBase(ctx, p.Path, rec, branchHint{slug: "sync-requests", records: true}); err != nil {
		return RequestsSynced{}, err
	}
	values, err := CommittedProcess(ctx, p.Path)
	if err != nil {
		return RequestsSynced{}, err
	}
	layout, err := requestLayout(values)
	if err != nil {
		return RequestsSynced{}, err
	}
	if err := layout.checkIgnored(ctx, p.Path); err != nil {
		return RequestsSynced{}, err
	}
	if _, err := kitPaths(values, RenderedPaths, rec.Live()); err != nil {
		return RequestsSynced{}, err
	}
	var out RequestsSynced
	type card struct {
		rel   string
		draft []byte
	}
	var cards []card
	var missing []string
	base, _ := liveBase(ctx, p.Path, name, values)
	lookup := newRequestCards(ctx, p.Path, layout, base)
	for _, q := range sortedRequests(rec.Requests) {
		if q.Status != RequestBacklog && q.Status != RequestRejected {
			continue
		}
		if q.Starting != "" {
			out.Skipped = append(out.Skipped, fmt.Sprintf("%s: being started, so its runner commits its card", q.Key))
			continue
		}
		existing := lookup.find(ctx, q, true)
		rel := existing.rel
		if existing.ref != "" && existing.ref != "HEAD" && existing.ref != workingCard {
			held := "its card already"
			if rel != layout.RequestCardPath(q.Key) {
				held = "its card at " + rel + " already"
			}
			out.Skipped = append(out.Skipped, fmt.Sprintf("%s: %s holds %s; merge %s into this branch to get it", q.Key, existing.ref, held, existing.ref))
			continue
		}
		if err := checkRequestFolders(p.Path, path.Dir(rel)); err != nil {
			return RequestsSynced{}, err
		}
		if err := checkRequestIgnore(ctx, p.Path, rel, false); err != nil {
			return RequestsSynced{}, err
		}
		if data, found, err := readRepoFile(p.Path, rel); err != nil {
			return RequestsSynced{}, err
		} else if found {
			if err := checkCard(q.Key, "the card "+rel, data); err != nil {
				return RequestsSynced{}, fmt.Errorf("%w; fix it, then retry", err)
			}
			if rel != layout.RequestCardPath(q.Key) {
				out.Reused = append(out.Reused, fmt.Sprintf("%s: reusing its existing card at %s", q.Key, rel))
			}
			cards = append(cards, card{rel: rel})
			continue
		}
		if tracked, err := git(ctx, p.Path, "ls-files", "--", rel); err != nil {
			return RequestsSynced{}, err
		} else if existing.ref == "HEAD" || tracked != "" || refHolding(ctx, p.Path, rel, "HEAD") != "" {
			return RequestsSynced{}, fmt.Errorf("%s is tracked but missing from the checkout; restore it, then retry", rel)
		}
		draft, err := syncDraft(s, q, rel)
		if err != nil {
			return RequestsSynced{}, err
		}
		if draft == nil {
			missing = append(missing, q.Key)
			continue
		}
		cards = append(cards, card{rel: rel, draft: draft})
	}
	if len(missing) > 0 {
		return RequestsSynced{}, fmt.Errorf("request(s) %s in backlog or rejected have no card in the checkout and their request runner left no draft, so the backlog would link to no card; write %s from the skill's card template %s, then retry",
			strings.Join(missing, ", "), layout.RequestCardPath(missing[0]), requestCardTemplate)
	}
	for _, c := range cards {
		if c.draft == nil {
			continue
		}
		if err := writeNew(p.Path, c.rel, c.draft, 0o644); err != nil {
			return out, err
		}
		out.Copied = append(out.Copied, c.rel)
	}
	for _, c := range cards {
		out.Cards = append(out.Cards, c.rel)
	}
	if len(out.Cards) > 0 {
		if o, err := gitLocked(ctx, p.Path, append([]string{"add", "--"}, out.Cards...)...); err != nil {
			return RequestsSynced{}, undoCopiedCards(ctx, p.Path, out.Copied, stageError(firstLine(o, err)))
		}
	}
	out.Commit, err = commitRendered(ctx, s, p, liveMessage(ctx, p.Path, "docs(project): sync requests"), RenderedPaths, out.Cards...)
	var staging stageError
	if errors.As(err, &staging) {
		return RequestsSynced{}, undoCopiedCards(ctx, p.Path, out.Copied, err)
	}
	return out, err
}

func undoCopiedCards(ctx context.Context, root string, copied []string, cause error) error {
	for _, rel := range copied {
		if err := os.Remove(filepath.Join(root, rel)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			cause = errors.Join(cause, fmt.Errorf("remove copied draft %s: %w", rel, err))
		}
	}
	if len(copied) > 0 {
		// Git may have staged the draft before the other paths failed.
		if out, err := gitLocked(ctx, root, append([]string{"rm", "-q", "--cached", "--ignore-unmatch", "--"}, copied...)...); err != nil {
			cause = errors.Join(cause, fmt.Errorf("unstage copied drafts: %s", firstLine(out, err)))
		}
	}
	return cause
}

// checkCard refuses card data of request key, called label, when its
// front matter names another key, or it holds what looks like a secret or
// contact details: sync commits it.
func checkCard(key, label string, data []byte) error {
	if err := checkCardKey(key, label, data); err != nil {
		return err
	}
	return checkCommittable(map[string]string{label: string(data)})
}

// syncDraft returns the draft card the latest request runner of q wrote
// in its out folder, nil when there is none. Only a regular file in that
// folder is read, never a symbolic link or a file a runner reported
// elsewhere. A draft that names another request, or holds what looks like
// a secret or contact details, is refused: the card is committed.
func syncDraft(s *state.Store, q Request, card string) ([]byte, error) {
	for _, id := range slices.Backward(q.Tasks) {
		t, err := s.Get(id)
		if err != nil {
			continue
		}
		outDir := filepath.Join(s.TaskDir(t.ID), "out")
		rel := q.Key + ".md"
		for _, o := range t.Outputs {
			if r, err := filepath.Rel(outDir, filepath.Clean(o)); err == nil && filepath.IsAbs(o) && filepath.IsLocal(r) && filepath.Base(r) == q.Key+".md" {
				rel = r
			}
		}
		path := filepath.Join(outDir, rel)
		data, found, err := readRepoFile(outDir, rel)
		if err != nil {
			return nil, fmt.Errorf("the draft card of %s: %w", q.Key, err)
		}
		if !found {
			continue
		}
		if err := checkCard(q.Key, "the draft card "+path, data); err != nil {
			return nil, fmt.Errorf("%w; fix it, or write the card yourself at %s, then retry", err, card)
		}
		return data, nil
	}
	return nil, nil
}

// frontMatterValue returns the value of key in the front matter of a
// markdown file, "" when it has none.
func frontMatterValue(data []byte, key string) string {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	front, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return ""
	}
	front, _, _ = strings.Cut(front, "\n---")
	for line := range strings.Lines(front) {
		if v, ok := strings.CutPrefix(line, key+":"); ok {
			v, _, _ = strings.Cut(v, " #")
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

// ReleaseOptions describe a release of a live project.
type ReleaseOptions struct {
	Version string
	// Date is the release's day; zero means Now's.
	Date, Now time.Time
}

// ReleaseNoted is what ReleaseNotes recorded.
type ReleaseNoted struct {
	// Reused names committed cards read at their existing paths.
	Reused        []string
	Version, Date string
	// Released are the keys of the requests now released, and Internal
	// those of them whose changelog line is internal.
	Released, Internal []string
	// Lines are the changelog lines, without ticket keys.
	Lines []string
	// Tool is the repository's own release tool, "" when the kit wrote
	// Changelog, the path of the changelog, and committed Commit.
	Tool, Changelog, Commit string
}

// ReleaseNotes releases the merged requests of live project name: it
// collects the changelog line of each from its card as HEAD has it, drops
// the internal ones and every ticket key, writes them under a
// "## <version> — <date>" heading at the top of the changelog, below an
// Unreleased section, and commits the changelog with the rendered records,
// the backlog among them, on the current branch. Each request records its
// release only once that commit is made. It refuses on the base branch, on
// a detached HEAD, while the checkout is busy and while the changelog has
// local changes or is ignored, before it writes anything; a later failure
// puts the changelog and the records back as they were and says how to
// retry. When the process standard records the repository's own release
// tool, it edits no file and commits nothing: it returns the lines for
// that tool and records the requests released.
func ReleaseNotes(ctx context.Context, s *state.Store, name string, o ReleaseOptions) (ReleaseNoted, error) {
	o.Version = strings.TrimSpace(o.Version)
	if !validVersion(o.Version) {
		return ReleaseNoted{}, fmt.Errorf("--version %q: want one version such as v1.3.0, of letters, digits, '.', '_', '+' and '-'", clip(o.Version, 40))
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	if o.Date.IsZero() {
		o.Date = o.Now
	}
	n := ReleaseNoted{Version: o.Version, Date: day(o.Date)}
	p, rec, err := liveRepository(ctx, s, name)
	if err != nil {
		return n, err
	}
	for _, q := range rec.Requests {
		if q.Release != nil && normVersion(q.Release.Version) == normVersion(o.Version) {
			return n, fmt.Errorf("%s of %s was released on %s; give the next version", q.Release.Version, name, q.Release.Date)
		}
	}
	values, err := CommittedProcess(ctx, p.Path)
	if err != nil {
		return n, fmt.Errorf("read %s: %w", ProcessPath, err)
	}
	if err := collectLines(ctx, s, p.Path, rec, values, &n); err != nil {
		return n, err
	}
	release := func(r *Record) error {
		for _, key := range n.Released {
			q, err := findRequest(r, key)
			if err != nil {
				return err
			}
			if q.Status != RequestMerged {
				return fmt.Errorf("%s is %s now, not merged; run release notes again", key, q.Status)
			}
			q.Status = RequestReleased
			q.Release = &RequestRelease{Version: n.Version, Date: n.Date}
		}
		text := releasedText(n.Version, n.Date, len(n.Released))
		if n.Tool != "" {
			text += "; the lines went to the repository's own release tool"
		}
		r.Decisions = append(r.Decisions, Decision{At: stamp(o.Now), Text: text})
		return nil
	}
	if n.Tool = ReleaseTool(values); n.Tool != "" {
		_, err := Update(s, name, release)
		return n, err
	}
	if n.Changelog, err = ChangelogPath(values); err != nil {
		return n, err
	}
	unlock, err := s.LockProject(name, "checkout")
	if err != nil {
		return n, err
	}
	defer unlock()
	if err := checkCheckout(ctx, s, p); err != nil {
		return n, err
	}
	if err := checkLiveBase(ctx, p.Path, rec, branchHint{slug: "release-" + n.Version, records: true, release: true}); err != nil {
		return n, err
	}
	old, _, err := readRepoFile(p.Path, n.Changelog)
	if err != nil {
		return n, err
	}
	if changed, err := git(ctx, p.Path, "status", "--porcelain", "--", n.Changelog); err != nil {
		return n, err
	} else if changed != "" {
		return n, fmt.Errorf("%s has local changes; commit or stash them first, so the release notes commit holds only its own block", n.Changelog)
	}
	if ignored, err := gitIgnores(ctx, p.Path, n.Changelog); err != nil {
		return n, err
	} else if ignored {
		return n, fmt.Errorf("git ignores %s, so release notes cannot commit it; take it out of the ignore rules, or record another changelog with: hrk project process set files.changelog=<path>, then retry", n.Changelog)
	}
	data, err := prependRelease(old, n.Version, n.Date, n.Lines)
	if err != nil {
		return n, fmt.Errorf("%s: %w", n.Changelog, err)
	}
	recordPaths, err := kitPaths(values, RenderedPaths, rec.Live())
	if err != nil {
		return n, err
	}

	// From here on a failure puts back what was written, so nothing is
	// half released and the same command runs again.
	retry := shellCommand([]string{"hrk", "project", "release", "notes", "--version", n.Version, "--date", n.Date, "--project", name})
	undo := func(cause error, paths ...string) error {
		paths = append([]string{n.Changelog}, paths...)
		if cmd, err := restoreHead(ctx, p.Path, paths); err != nil {
			return fmt.Errorf("%w\nnothing is released, but putting %s back failed (%v); put it back with:\n  %s\nthen retry with:\n  %s",
				cause, strings.Join(paths, ", "), err, cmd, retry)
		}
		return fmt.Errorf("%w\nnothing is released and %s is as it was; fix the cause, then retry with:\n  %s", cause, n.Changelog, retry)
	}
	full := filepath.Join(p.Path, n.Changelog)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return n, undo(fmt.Errorf("create %s: %w", filepath.Dir(n.Changelog), err))
	}
	if err := fsutil.WriteFileAtomic(full, data, 0o644); err != nil {
		return n, undo(fmt.Errorf("write %s: %w", n.Changelog, err))
	}
	if out, err := gitLocked(ctx, p.Path, "add", "--", n.Changelog); err != nil {
		return n, undo(fmt.Errorf("git add: %s", firstLine(out, err)))
	}
	msg := liveMessage(ctx, p.Path, "docs(changelog): release notes for "+n.Version)
	n.Commit, err = commitRenderedWith(ctx, s, p, msg, RenderedPaths, release, branchHint{slug: "release-" + n.Version, records: true, release: true}, n.Changelog)
	var refused *commitError
	switch {
	case err == nil:
		return n, nil
	case n.Commit != "":
		return n, fmt.Errorf("%w\nthe requests are not recorded released; undo the commit with:\n  %s\nthen retry with:\n  %s",
			err, shellCommand([]string{"git", "-C", p.Path, "reset", "--keep", "HEAD~1"}), retry)
	case errors.As(err, &refused):
		// Its hand commit would commit a release the record lacks.
		err = fmt.Errorf("commit failed: %s", refused.reason)
	}
	return n, undo(err, recordPaths...)
}

// restoreHead puts paths back in the index and the working tree as HEAD
// has them; a path HEAD lacks is taken out of both. It returns the shell
// command that does the same, for the user to run when it fails.
func restoreHead(ctx context.Context, root string, paths []string) (string, error) {
	var tracked, added []string
	for _, rel := range paths {
		if slices.Contains(RenderedPaths, rel) {
			allowed, err := writable(root, []string{rel})
			if err != nil {
				return "", err
			}
			if len(allowed) == 0 {
				continue
			}
		}
		if _, err := git(ctx, root, "cat-file", "-e", "HEAD:"+rel); err == nil {
			tracked = append(tracked, rel)
		} else {
			added = append(added, rel)
		}
	}
	var cmds []string
	restore := append([]string{"restore", "--source=HEAD", "--staged", "--worktree", "--"}, tracked...)
	if len(tracked) > 0 {
		cmds = append(cmds, shellCommand(append([]string{"git", "-C", root}, restore...)))
	}
	for _, rel := range added {
		cmds = append(cmds, shellCommand([]string{"git", "-C", root, "rm", "-q", "--cached", "--ignore-unmatch", "--", rel}),
			shellCommand([]string{"rm", "-f", "--", filepath.Join(root, rel)}))
	}
	cmd := strings.Join(cmds, " && ")
	if len(tracked) > 0 {
		if out, err := gitLocked(ctx, root, restore...); err != nil {
			return cmd, fmt.Errorf("git restore: %s", firstLine(out, err))
		}
	}
	for _, rel := range added {
		if out, err := gitLocked(ctx, root, "rm", "-q", "--cached", "--ignore-unmatch", "--", rel); err != nil {
			return cmd, fmt.Errorf("git rm: %s", firstLine(out, err))
		}
		if err := os.Remove(filepath.Join(root, rel)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return cmd, err
		}
	}
	return cmd, nil
}

// collectLines fills n with the merged requests of rec and the changelog
// lines of their cards as HEAD of the checkout at root has them, so a card
// edited or written but not committed counts for nothing. It refuses when
// no request is merged, names every merged request whose card is not
// committed or has no changelog line, and refuses a line that still holds
// a ticket key, held nothing but keys, or looks like it holds a secret or
// contact details.
func collectLines(ctx context.Context, s *state.Store, root string, rec Record, values map[string]string, n *ReleaseNoted) error {
	layout, err := requestLayout(values)
	if err != nil {
		return err
	}
	keys := ticketKeys(rec, values)
	base, _ := liveBase(ctx, root, rec.Name, values)
	lookup := newRequestCards(ctx, root, layout, base)
	var missing []string
	var unfilled, empty []string
	var unfilledCard, emptyCard string
	for _, q := range sortedRequests(rec.Requests) {
		if q.Status != RequestMerged {
			continue
		}
		n.Released = append(n.Released, q.Key)
		existing := lookup.find(ctx, q, false)
		card, data := existing.rel, existing.data
		if existing.ref != "HEAD" {
			// A path present in HEAD can block the merge that would bring
			// in a valid card. Keep the error for a non-regular file.
			if _, _, err := readRequestBlob(ctx, root, "HEAD", card); err != nil {
				return err
			}
			missing = append(missing, missingCard(s, rec, root, q.Key, existing))
			continue
		}
		if card != layout.RequestCardPath(q.Key) {
			n.Reused = append(n.Reused, fmt.Sprintf("%s: using the existing card at %s", q.Key, card))
		}
		entries := cardChangelog(data)
		switch {
		case templateChangelog(data):
			unfilled = append(unfilled, q.Key)
			unfilledCard = firstOf(unfilledCard, card)
			continue
		case len(entries) == 0:
			empty = append(empty, q.Key)
			emptyCard = firstOf(emptyCard, card)
			continue
		}
		var lines []string
		for _, e := range entries {
			if internalLine(e) {
				continue
			}
			label := "the changelog line of " + q.Key
			line, err := userLine(label, e, keys)
			if err == nil {
				err = checkCommittable(map[string]string{label: line})
			}
			if err != nil {
				return fmt.Errorf("%w; fix it in %s and commit it, then retry", err, card)
			}
			lines = append(lines, line)
		}
		if len(lines) == 0 {
			n.Internal = append(n.Internal, q.Key)
		}
		n.Lines = append(n.Lines, lines...)
	}
	switch {
	case len(n.Released) == 0:
		return fmt.Errorf("%s has no merged request waiting for a release: a request in review becomes merged once the cleanup check of hrk wait or hrk cleanup finds its work branch merged, or, when it was merged where cleanup does not look, with: hrk project request set <KEY> merged --project %s; see the requests with: hrk project request list --project %s",
			rec.Name, rec.Name, rec.Name)
	case len(unfilled) > 0:
		return fmt.Errorf("the card of merged request(s) %s still holds the card template's changelog line, not one written for this change; write one sentence for the product's users, or \"internal\" when they see no change, under %q in %s, commit it, then retry",
			strings.Join(unfilled, ", "), "## "+changelogSection, unfilledCard)
	case len(empty) > 0:
		return fmt.Errorf("the committed card of merged request(s) %s has no %q section; write the line, \"internal\" when users see no change, in %s, commit it, then retry",
			strings.Join(empty, ", "), "## "+changelogSection, emptyCard)
	case len(missing) > 0:
		return fmt.Errorf("release notes read the changelog line from each merged request's card as this branch commits it, and these cards are missing:\n%s\nthen retry", strings.Join(missing, "\n"))
	}
	return nil
}

// missingCard gives the merge to make or the path to write before
// release notes can read the request card at HEAD.
func missingCard(s *state.Store, rec Record, root, key string, card requestCard) string {
	if card.ref != "" {
		return fmt.Sprintf("- %s: %s holds %s, this branch does not; merge it into this branch: %s",
			key, card.ref, card.rel, shellCommand([]string{"git", "-C", root, "merge", card.ref}))
	}
	line := fmt.Sprintf("- %s: no branch the kit reads holds %s; write it from the skill's card template %s, with the line for the product's users or \"internal\" under %q, and commit it on this branch", key, card.rel, requestCardTemplate, "## "+changelogSection)
	return line + epicCardNote(s, rec, key, card.rel)
}

// refHolding returns the first of refs at which rel is committed, "" when
// none holds it or a ref does not exist.
func refHolding(ctx context.Context, root, rel string, refs ...string) string {
	for _, ref := range refs {
		if _, err := git(ctx, root, "cat-file", "-e", ref+":"+rel); err == nil {
			return ref
		}
	}
	return ""
}

// epicCardNote is what missingCard adds for request key when it is the
// epic of one of rec's initiatives: close commits the card of an open
// one; for a closed one, which close no longer takes, the user commits it
// by hand, or copies the draft its request runner wrote. "" otherwise.
func epicCardNote(s *state.Store, rec Record, key, card string) string {
	i := slices.IndexFunc(rec.Initiatives, func(in Initiative) bool { return in.Epic == key })
	if i < 0 {
		return ""
	}
	in := rec.Initiatives[i]
	if in.Closed.IsZero() {
		return fmt.Sprintf(" (it is the epic of initiative %s: initiative close commits its card, from this checkout or from the draft its request runner left)", in.Slug)
	}
	note := fmt.Sprintf(" (it is the epic of initiative %s, closed already, so no kit command commits its card: commit %s by hand", in.Slug, card)
	if q, err := findRequest(&rec, key); err == nil && q.LastTask() != "" {
		note += fmt.Sprintf(", or copy it from the request runner's out folder: %s", filepath.Join(s.TaskDir(q.LastTask()), "out", key+".md"))
	}
	return note + ")"
}

// cardChangelog returns the entries of a request card's changelog line
// section: each bullet and each paragraph, with the lines that continue it.
// A section left as the request or phase card template has it holds none.
func cardChangelog(data []byte) []string {
	section := changelogSectionOf(data, changelogSection)
	if templateChangelog(data) {
		return nil
	}
	var entries []string
	open := false // the last entry takes the next line of text
	for line := range strings.Lines(section) {
		line = strings.TrimSpace(line)
		b, bullet := cutBullet(line)
		switch {
		case line == "":
			open = false
		case bullet || !open:
			if !bullet {
				b = line
			}
			entries, open = append(entries, b), true
		default:
			entries[len(entries)-1] += " " + line
		}
	}
	var out []string
	for _, e := range entries {
		if e = strings.Trim(oneLine(e), "\"'`“”"); e != "" {
			out = append(out, e)
		}
	}
	return out
}

// templateChangelog reports whether the changelog line section of a card
// is still as the request card template or the phase card template has
// it: the runner left the placeholder, which is no line for users.
func templateChangelog(data []byte) bool {
	section := oneLine(changelogSectionOf(data, changelogSection))
	for _, name := range []string{requestCardTemplate, phaseCardTemplate} {
		if t, err := skill.Files.ReadFile(name); err == nil && section != "" && section == oneLine(changelogSectionOf(t, changelogSection)) {
			return true
		}
	}
	return false
}

func cutBullet(line string) (string, bool) {
	for _, mark := range []string{"- ", "* ", "+ "} {
		if rest, ok := strings.CutPrefix(line, mark); ok {
			return rest, true
		}
	}
	return "", false
}

// changelogSectionOf returns the text under the "## <heading>" line of a
// markdown file, up to the next heading of level one or two.
func changelogSectionOf(data []byte, heading string) string {
	var b strings.Builder
	in := false
	for line := range strings.Lines(strings.ReplaceAll(string(data), "\r\n", "\n")) {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "# ") || strings.HasPrefix(trimmed, "## ") {
			if in {
				break
			}
			in = strings.EqualFold(strings.TrimSpace(strings.TrimLeft(trimmed, "#")), heading)
			continue
		}
		if in {
			b.WriteString(line)
		}
	}
	return strings.TrimSpace(b.String())
}

// internalLine reports whether a changelog entry says users see no change:
// "internal", alone or followed by a reason.
func internalLine(e string) bool {
	e = strings.ToLower(strings.Trim(e, " .\"'`“”"))
	if e == "internal" {
		return true
	}
	for _, sep := range []string{":", " -", " –", " —", " ("} {
		if strings.HasPrefix(e, "internal"+sep) {
			return true
		}
	}
	return false
}

// ticketKeys matches the ticket keys of the project, those of its
// jira.key and of the keys its requests carry, in any case: one key or a
// list of them, with a colon after them, or with the brackets around them
// when both are there.
func ticketKeys(rec Record, values map[string]string) *regexp.Regexp {
	var prefixes []string
	if jira := strings.TrimSpace(values["jira.key"]); jiraKey.MatchString(jira) {
		prefixes = append(prefixes, jira)
	}
	for _, q := range rec.Requests {
		if prefix, _, ok := strings.Cut(q.Key, "-"); ok && !slices.Contains(prefixes, prefix) {
			prefixes = append(prefixes, regexp.QuoteMeta(prefix))
		}
	}
	if len(prefixes) == 0 {
		return nil
	}
	key := `(?:` + strings.Join(prefixes, "|") + `)-[0-9]+\b`
	list := `\b` + key + `(?:\s*(?:,|/|&|\band\b)\s*` + key + `)*`
	return regexp.MustCompile(`(?i)\(\s*` + list + `\s*\)|\[\s*` + list + `\s*\]|` + list + `:?`)
}

// userLine is changelog entry e, called label, as the product's users read
// it: without the project's ticket keys and without links to the tracker.
// It refuses an entry that held nothing but keys, and one that still holds
// what reads as a ticket key of another project, such as PROJ-77.
func userLine(label, e string, keys *regexp.Regexp) (string, error) {
	line := markdownLink.ReplaceAllStringFunc(e, func(m string) string {
		if sub := markdownLink.FindStringSubmatch(m); trackerURL(sub[2], keys) {
			return sub[1]
		}
		return m
	})
	line = bareURL.ReplaceAllStringFunc(line, func(u string) string {
		if trackerURL(u, keys) {
			return " "
		}
		return u
	})
	if keys != nil {
		line = keys.ReplaceAllString(line, " ")
	}
	line = spaceAfterOpen.ReplaceAllString(oneLine(line), "$1")
	line = spaceBeforePunct.ReplaceAllString(line, "$1")
	line = spaceBeforePunct.ReplaceAllString(oneLine(emptyBrackets.ReplaceAllString(line, " ")), "$1")
	line = strings.TrimSpace(strings.TrimLeft(line, ":;,-–— "))
	if line == "" {
		return "", fmt.Errorf("%s holds nothing but ticket keys; write the change for the product's users, or \"internal\" when they see none", label)
	}
	if key := otherTicketKey(line); key != "" {
		return "", fmt.Errorf("%s still holds %s, which reads as a ticket key, and the changelog is for the product's users; take it out", label, key)
	}
	return line, nil
}

// trackerURL reports whether web address u points at a ticket: it names a
// ticket key or is a Jira address.
func trackerURL(u string, keys *regexp.Regexp) bool {
	lower := strings.ToLower(u)
	return keys != nil && keys.MatchString(u) || otherTicketKey(u) != "" ||
		strings.Contains(lower, ".atlassian.net") || strings.Contains(lower, "/browse/")
}

// otherTicketKey returns the first run of s shaped like a ticket key that
// is not a well-known name such as SHA-256, "" when there is none.
func otherTicketKey(s string) string {
	for _, m := range anyTicketKey.FindAllString(s, -1) {
		if prefix, _, _ := strings.Cut(m, "-"); !slices.Contains(keyLikeNames, prefix) {
			return m
		}
	}
	return ""
}

// prependRelease puts the block of version at the top of changelog old:
// before its first "## " heading of a release, so below an Unreleased
// section, after its title and any text that leads it, or at its end when
// it has none. An empty changelog gets a "# Changelog" title. The block
// takes the line ending most of old's lines have. A version already under
// a heading is refused.
func prependRelease(old []byte, version, date string, lines []string) ([]byte, error) {
	text := string(old)
	eol := "\n"
	if crlf := strings.Count(text, "\r\n"); crlf > 0 && 2*crlf >= strings.Count(text, "\n") {
		eol = "\r\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## %s — %s\n\n", version, date)
	if len(lines) == 0 {
		b.WriteString("- No changes for users.\n")
	}
	for _, l := range lines {
		fmt.Fprintf(&b, "- %s\n", l)
	}
	block := strings.ReplaceAll(b.String(), "\n", eol)
	if strings.TrimSpace(text) == "" {
		return []byte("# Changelog" + eol + eol + block), nil
	}
	at := -1
	offset := 0
	for line := range strings.Lines(text) {
		if rest, ok := strings.CutPrefix(line, "## "); ok {
			v := headingVersion(rest)
			if normVersion(v) == normVersion(version) {
				return nil, fmt.Errorf("it already has a heading for %s", version)
			}
			if at < 0 && !strings.EqualFold(v, "unreleased") {
				at = offset
			}
		}
		offset += len(line)
	}
	if at < 0 {
		return []byte(strings.TrimRight(text, "\r\n") + eol + eol + block), nil
	}
	before := text[:at]
	if before != "" && !strings.HasSuffix(before, eol+eol) {
		before += eol
	}
	return []byte(before + block + eol + text[at:]), nil
}

// headingVersion is the version a changelog heading names, without
// brackets: "v1.3.0" for "[v1.3.0](link) (2026-12-12)", "Unreleased" for
// "[Unreleased]".
func headingVersion(rest string) string {
	f := strings.Fields(rest)
	if len(f) == 0 {
		return ""
	}
	v := strings.TrimPrefix(f[0], "[")
	v, _, _ = strings.Cut(v, "]")
	return v
}

// readRepoFile reads rel in the checkout at root; found is false when
// there is none. It refuses a path that is not a regular file, such as a
// symbolic link, or whose folder leads outside root.
func readRepoFile(root, rel string) (data []byte, found bool, err error) {
	full := filepath.Join(root, rel)
	if dir, err := filepath.EvalSymlinks(filepath.Dir(full)); err == nil {
		if top, err := filepath.EvalSymlinks(root); err == nil && dir != top && !state.Within(top, dir) {
			return nil, false, fmt.Errorf("the folder of %s leads outside %s; the kit writes only inside the repository", rel, root)
		}
	}
	info, err := os.Lstat(full)
	switch {
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		return nil, false, nil
	case err != nil:
		return nil, false, err
	case !info.Mode().IsRegular():
		return nil, false, fmt.Errorf("%s is not a regular file; the kit reads and writes it only as one", rel)
	}
	data, err = os.ReadFile(full)
	return data, err == nil, err
}

// liveRepository returns live project name and its record, refusing a
// project still being set up, one whose folder is gone or is no git
// repository, and one that is not live.
func liveRepository(ctx context.Context, s *state.Store, name string) (state.Project, Record, error) {
	p, err := s.ProjectByName(name)
	if err != nil {
		return p, Record{}, err
	}
	if p.Reserved {
		return p, Record{}, fmt.Errorf("project %s is still being set up", name)
	}
	if err := checkRepository(ctx, p); err != nil {
		return p, Record{}, err
	}
	rec, err := Load(s, name)
	if err != nil {
		return p, rec, err
	}
	return p, rec, requireLive(rec)
}
