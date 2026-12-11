package project

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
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
	// releasedDecision reads the decision release notes records, which is
	// where the backlog finds each request's release.
	releasedDecision = regexp.MustCompile(`^released (\S+) dated ([0-9]{4}-[0-9]{2}-[0-9]{2}): ([^;]+)`)
	// spaceBeforePunct is a space left before punctuation once a ticket
	// key is taken out of a line.
	spaceBeforePunct = regexp.MustCompile(`\s+([.,;:!?)])`)
)

// releasedText is the decision release notes records for keys.
func releasedText(version, date string, keys []string) string {
	return fmt.Sprintf("released %s dated %s: %s", version, date, strings.Join(keys, ", "))
}

// releases maps the key of each request a release notes run released to
// its version and date, as "v1.3.0 (2026-12-12)".
func releases(rec Record) map[string]string {
	out := map[string]string{}
	for _, d := range rec.Decisions {
		m := releasedDecision.FindStringSubmatch(d.Text)
		if m == nil {
			continue
		}
		for _, key := range strings.Split(m[3], ", ") {
			out[strings.TrimSpace(key)] = m[1] + " (" + m[2] + ")"
		}
	}
	return out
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
// whose committed process standard records values.
func ChangelogPath(values map[string]string) string {
	it, _ := ProcessItemByKey("files.changelog")
	return kitFilePath(it, values)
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
	// Copied the keys whose card was copied from its request runner's
	// draft. Missing are the keys whose card is nowhere: not in the
	// checkout, and no draft of their request runner.
	Cards, Copied, Missing []string
	// Commit is the new commit, "" when everything was up to date.
	Commit string
}

// SyncRequests commits, on the current branch of live project name, the
// cards of the requests that get no code, those in backlog or rejected,
// with the rendered records, the backlog among them. A card already in the
// checkout is committed as it is; else the draft its request runner wrote
// in its out folder is copied first, when it names the request and holds
// no secret or contact details. It refuses on the base branch, on a
// detached HEAD and while the checkout is busy.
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
	if err := checkLiveBase(ctx, p.Path, rec); err != nil {
		return RequestsSynced{}, err
	}
	var out RequestsSynced
	type card struct {
		key, rel string
		draft    []byte
	}
	var cards []card
	for _, q := range sortedRequests(rec.Requests) {
		if q.Status != RequestBacklog && q.Status != RequestRejected {
			continue
		}
		rel := RequestCardPath(q.Key)
		if _, found, err := readRepoFile(p.Path, rel); err != nil {
			return RequestsSynced{}, err
		} else if found {
			cards = append(cards, card{key: q.Key, rel: rel})
			continue
		}
		draft, err := syncDraft(s, q)
		if err != nil {
			return RequestsSynced{}, err
		}
		if draft == nil {
			out.Missing = append(out.Missing, q.Key)
			continue
		}
		cards = append(cards, card{key: q.Key, rel: rel, draft: draft})
	}
	for _, c := range cards {
		if c.draft == nil {
			continue
		}
		if err := writeNew(p.Path, c.rel, c.draft, 0o644); err != nil {
			return out, err
		}
		out.Copied = append(out.Copied, c.key)
	}
	for _, c := range cards {
		out.Cards = append(out.Cards, c.rel)
	}
	if len(out.Cards) > 0 {
		if o, err := gitLocked(ctx, p.Path, append([]string{"add", "--"}, out.Cards...)...); err != nil {
			return out, fmt.Errorf("git add: %s", firstLine(o, err))
		}
	}
	out.Commit, err = commitRendered(ctx, s, p, ticketMessage(ctx, p.Path, "", "docs(project): sync requests"), RenderedPaths, out.Cards...)
	return out, err
}

// syncDraft returns the draft card the latest request runner of q wrote
// in its out folder, nil when there is none. A draft that names another
// request, or holds what looks like a secret or contact details, is
// refused: the card is committed.
func syncDraft(s *state.Store, q Request) ([]byte, error) {
	for _, id := range slices.Backward(q.Tasks) {
		t, err := s.Get(id)
		if err != nil {
			continue
		}
		path := filepath.Join(s.TaskDir(t.ID), "out", q.Key+".md")
		for _, o := range t.Outputs {
			if filepath.Base(o) == q.Key+".md" {
				path = o
			}
		}
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read the draft card of %s: %w", q.Key, err)
		}
		fix := fmt.Sprintf("fix it, or write the card yourself at %s, then retry", RequestCardPath(q.Key))
		if key := frontMatterValue(data, "key"); key != q.Key {
			return nil, fmt.Errorf("the draft card %s of %s names key %q, not %s; %s", path, q.Key, clip(key, 20), q.Key, fix)
		}
		if err := checkCommittable(map[string]string{"the draft card " + path: string(data)}); err != nil {
			return nil, fmt.Errorf("%w; %s", err, fix)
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
// collects the changelog line of each from its card in the checkout,
// drops the internal ones and every ticket key, writes them under a
// "## <version> — <date>" heading at the top of the changelog, records
// the requests released and commits the changelog with the rendered
// records, the backlog among them, on the current branch. It refuses on
// the base branch, on a detached HEAD, while the checkout is busy and
// while the changelog has local changes. When the process standard
// records the repository's own release tool, it edits no file and commits
// nothing: it returns the lines for that tool and records the requests
// released.
func ReleaseNotes(ctx context.Context, s *state.Store, name string, o ReleaseOptions) (ReleaseNoted, error) {
	o.Version = strings.TrimSpace(o.Version)
	if !releaseVersion.MatchString(o.Version) || !strings.ContainsAny(o.Version, "0123456789") {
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
	for _, d := range rec.Decisions {
		if m := releasedDecision.FindStringSubmatch(d.Text); m != nil && m[1] == o.Version {
			return n, fmt.Errorf("%s of %s was released on %s; give the next version", o.Version, name, m[2])
		}
	}
	values, err := CommittedProcess(ctx, p.Path)
	if err != nil {
		return n, fmt.Errorf("read %s: %w", ProcessPath, err)
	}
	if err := collectLines(p.Path, rec, values, &n); err != nil {
		return n, err
	}
	record := func() error {
		_, err := Update(s, name, func(r *Record) error {
			for _, key := range n.Released {
				q, err := findRequest(r, key)
				if err != nil {
					return err
				}
				if q.Status != RequestMerged {
					return fmt.Errorf("%s is %s now, not merged; run release notes again", key, q.Status)
				}
				q.Status = RequestReleased
			}
			text := releasedText(n.Version, n.Date, n.Released)
			if n.Tool != "" {
				text += "; the lines went to the repository's own release tool"
			}
			r.Decisions = append(r.Decisions, Decision{At: stamp(o.Now), Text: text})
			return nil
		})
		return err
	}
	if n.Tool = ReleaseTool(values); n.Tool != "" {
		return n, record()
	}
	n.Changelog = ChangelogPath(values)
	unlock, err := s.LockProject(name, "checkout")
	if err != nil {
		return n, err
	}
	defer unlock()
	if err := checkCheckout(ctx, s, p); err != nil {
		return n, err
	}
	if err := checkLiveBase(ctx, p.Path, rec); err != nil {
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
	data, err := prependRelease(old, n.Version, n.Date, n.Lines)
	if err != nil {
		return n, fmt.Errorf("%s: %w", n.Changelog, err)
	}
	if err := fsutil.WriteFileAtomic(filepath.Join(p.Path, n.Changelog), data, 0o644); err != nil {
		return n, fmt.Errorf("write %s: %w", n.Changelog, err)
	}
	if out, err := gitLocked(ctx, p.Path, "add", "--", n.Changelog); err != nil {
		return n, fmt.Errorf("git add: %s", firstLine(out, err))
	}
	if err := record(); err != nil {
		return n, fmt.Errorf("%s is written, but the release is not recorded: %w", n.Changelog, err)
	}
	msg := ticketMessage(ctx, p.Path, "", "docs(changelog): release notes for "+n.Version)
	if n.Commit, err = commitRendered(ctx, s, p, msg, RenderedPaths, n.Changelog); err != nil {
		return n, fmt.Errorf("the requests are recorded released in %s, but not committed: %w", n.Version, err)
	}
	return n, nil
}

// collectLines fills n with the merged requests of rec and the changelog
// lines of their cards. It refuses when no request is merged, and names
// every merged request whose card is missing from the checkout or has no
// changelog line.
func collectLines(root string, rec Record, values map[string]string, n *ReleaseNoted) error {
	keys := ticketKeys(rec, values)
	var missing []string
	for _, q := range sortedRequests(rec.Requests) {
		if q.Status != RequestMerged {
			continue
		}
		n.Released = append(n.Released, q.Key)
		data, found, err := readRepoFile(root, RequestCardPath(q.Key))
		if err != nil {
			return err
		}
		entries := cardChangelog(data)
		if !found || len(entries) == 0 {
			missing = append(missing, q.Key)
			continue
		}
		var lines []string
		for _, e := range entries {
			if internalLine(e) {
				continue
			}
			line := stripTicketKeys(e, keys)
			if line == "" {
				continue
			}
			if err := checkCommittable(map[string]string{"the changelog line of " + q.Key: line}); err != nil {
				return fmt.Errorf("%w; fix it in %s", err, RequestCardPath(q.Key))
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
		return fmt.Errorf("%s has no merged request waiting for a release; see the requests with: hrk project request list --project %s", rec.Name, rec.Name)
	case len(missing) > 0:
		return fmt.Errorf("the card of merged request(s) %s is not in this checkout or has no %q section; merge the base branch into this one, or write the line, \"internal\" when users see no change, in %s, then retry",
			strings.Join(missing, ", "), "## "+changelogSection, RequestCardPath(missing[0]))
	}
	return nil
}

// cardChangelog returns the entries of a request card's changelog line
// section: each bullet and each paragraph, with the lines that continue it.
// A section left as the card template has it holds none.
func cardChangelog(data []byte) []string {
	section := changelogSectionOf(data, changelogSection)
	if template, err := skill.Files.ReadFile(requestCardTemplate); err == nil && oneLine(section) == oneLine(changelogSectionOf(template, changelogSection)) {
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

// ticketKeys matches the ticket keys of the project: those of its jira.key
// and of the keys its requests carry, with brackets around them and a
// colon after them.
func ticketKeys(rec Record, values map[string]string) *regexp.Regexp {
	var prefixes []string
	if jira := strings.TrimSpace(values["jira.key"]); jiraKey.MatchString(jira) {
		prefixes = append(prefixes, jira)
	}
	for _, q := range rec.Requests {
		if prefix, _, ok := strings.Cut(q.Key, "-"); ok && !slices.Contains(prefixes, prefix) {
			prefixes = append(prefixes, prefix)
		}
	}
	if len(prefixes) == 0 {
		return nil
	}
	return regexp.MustCompile(`[\[(]?\b(?:` + strings.Join(prefixes, "|") + `)-[0-9]+\b[\])]?:?`)
}

// stripTicketKeys takes the ticket keys keys matches out of line: the
// changelog is written for the product's users, who know no ticket.
func stripTicketKeys(line string, keys *regexp.Regexp) string {
	if keys != nil {
		line = keys.ReplaceAllString(line, " ")
	}
	line = spaceBeforePunct.ReplaceAllString(oneLine(line), "$1")
	return strings.TrimSpace(strings.TrimLeft(line, ":;,-–— "))
}

// prependRelease puts the block of version at the top of changelog old:
// before its first "## " heading, after its title and any text that
// leads it, or at its end when it has none. An empty changelog gets a
// "# Changelog" title. A version already under a heading is refused.
func prependRelease(old []byte, version, date string, lines []string) ([]byte, error) {
	var block strings.Builder
	fmt.Fprintf(&block, "## %s — %s\n\n", version, date)
	if len(lines) == 0 {
		block.WriteString("- No changes for users.\n")
	}
	for _, l := range lines {
		fmt.Fprintf(&block, "- %s\n", l)
	}
	text := string(old)
	if strings.TrimSpace(text) == "" {
		return []byte("# Changelog\n\n" + block.String()), nil
	}
	at := -1
	offset := 0
	for line := range strings.Lines(text) {
		if rest, ok := strings.CutPrefix(line, "## "); ok {
			if headingVersion(rest) == strings.TrimPrefix(version, "v") {
				return nil, fmt.Errorf("it already has a heading for %s", version)
			}
			if at < 0 {
				at = offset
			}
		}
		offset += len(line)
	}
	if at < 0 {
		return []byte(strings.TrimRight(text, "\n") + "\n\n" + block.String()), nil
	}
	return []byte(text[:at] + block.String() + "\n" + text[at:]), nil
}

// headingVersion is the version a changelog heading names, without a
// leading v or brackets: "1.3.0" for "[v1.3.0](link) (2026-12-12)".
func headingVersion(rest string) string {
	f := strings.Fields(rest)
	if len(f) == 0 {
		return ""
	}
	v := strings.TrimPrefix(f[0], "[")
	v, _, _ = strings.Cut(v, "]")
	return strings.TrimPrefix(v, "v")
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
