package project

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/state"
)

var updateGolden = flag.Bool("update-golden", false, "rewrite the golden files of the backlog and changelog tests")

// golden compares got with testdata/name, or rewrites the file with
// -update-golden.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -run %s -update-golden to write it)", err, t.Name())
	}
	if got != string(want) {
		t.Errorf("%s differs:\n%s\nwant:\n%s", name, got, want)
	}
}

var releaseDay = time.Date(2026, 12, 12, 0, 0, 0, 0, time.Local)

func TestRenderBacklogRequests(t *testing.T) {
	rec := NewRecord("demo-app")
	rec.Mode = ModeLive
	rec.Adoption = &Adoption{Commit: "abc", At: adoptedAt}
	rec.Backlog = []BacklogItem{
		{ID: "B1", Text: "Dark mode", At: requestAt, Status: BacklogOpen},
		{ID: "B2", Text: "Export chats", At: requestAt, Status: BacklogPlanned, To: "GCD-30"},
	}
	rec.Requests = []Request{
		{Key: "GCD-30", Title: "Export chats", Class: "medium", Status: RequestBacklog, Source: "B2", Opened: requestAt},
		{
			Key: "GCD-9", Title: "Fix | pipe in title", Class: "small", Route: RouteFix, Status: RequestReleased, Source: "Jira GCD-9", Opened: requestAt,
			Release: &RequestRelease{Version: "v1.2.0", Date: "2026-12-01"},
		},
		{Key: "GCD-10", Title: "Filter chats by agent", Class: "small", Route: RouteFix, Status: RequestMerged, Source: "Jira GCD-10; chat", Opened: requestAt},
		{Key: "GCD-11", Status: RequestIntake},
		{Key: "GCD-12", Title: "Old import", Status: RequestReleased, Opened: requestAt},
	}
	rec.Decisions = []Decision{{At: requestAt, Text: releasedText("v1.2.0", "2026-12-01", 1)}}
	golden(t, "backlog-live.golden", render(t, rec, BacklogPath))

	// A live project without requests yet says so; a project made by new
	// keeps its backlog as it was.
	rec.Requests, rec.Backlog = nil, nil
	if got := render(t, rec, BacklogPath); !strings.Contains(got, "## Requests\n\nNone yet.\n\n## Ideas\n\nEmpty.\n") {
		t.Errorf("empty live backlog:\n%s", got)
	}
	if got := render(t, NewRecord("demo-app"), BacklogPath); strings.Contains(got, "## ") {
		t.Errorf("a project that is not live got the request table:\n%s", got)
	}
}

func TestPrependRelease(t *testing.T) {
	old := "# Changelog\n\nAll notable changes.\n\n## [1.2.0](https://example.com/compare) (2026-12-01)\n\n- Earlier change.\n"
	got, err := prependRelease([]byte(old), "v1.3.0", "2026-12-12", []string{"Filter chats by agent.", "Faster search."})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "changelog-prepend.golden", string(got))

	if got, _ := prependRelease(nil, "v1.0.0", "2026-12-12", nil); string(got) != "# Changelog\n\n## v1.0.0 — 2026-12-12\n\n- No changes for users.\n" {
		t.Errorf("new changelog:\n%s", got)
	}
	if got, _ := prependRelease([]byte("# Changes\n\nNothing yet.\n"), "v1.0.0", "2026-12-12", []string{"First."}); string(got) != "# Changes\n\nNothing yet.\n\n## v1.0.0 — 2026-12-12\n\n- First.\n" {
		t.Errorf("changelog without a release:\n%s", got)
	}
	for _, v := range []string{"v1.2.0", "1.2.0"} {
		if _, err := prependRelease([]byte(old), v, "2026-12-12", nil); err == nil || !strings.Contains(err.Error(), "already has a heading") {
			t.Errorf("%s again: %v", v, err)
		}
	}
}

func TestCardChangelogDropsInternalLinesAndTicketKeys(t *testing.T) {
	keys := ticketKeys(Record{Requests: []Request{{Key: "OPS-3"}}}, map[string]string{"jira.key": "GCD"})
	for _, c := range []struct {
		name, section string
		want          []string
		err           string
	}{
		{"one sentence", "Filter chats by the agent in charge (GCD-25).", []string{"Filter chats by the agent in charge."}, ""},
		{"key first", "\"GCD-25: Filter chats.\"", []string{"Filter chats."}, ""},
		{"bullets", "- [GCD-25] Filter chats.\n- internal: refactor the query\n* Faster search for OPS-3 users,\n  on every page.", []string{"Filter chats.", "Faster search for users, on every page."}, ""},
		{"internal", "internal", nil, ""},
		{"internal with a reason", "Internal (refactor only).", nil, ""},
		{"names shaped like keys stay", "Checksums now use SHA-256, UTF-8 and ISO-8601 days; fixes CVE-2026-1234.", []string{"Checksums now use SHA-256, UTF-8 and ISO-8601 days; fixes CVE-2026-1234."}, ""},
		{"template left as it is", "One sentence for the product's users, or \"internal\" when users see no change.", nil, ""},
		{"phase template left as it is", "internal, unless this phase changes what users see: then one sentence for them.", nil, ""},
		{"empty", "", nil, ""},
		{"lower case key", "Fixes gcd-25 filter.", []string{"Fixes filter."}, ""},
		{"key inside a bracket", "Filter chats (see GCD-25).", []string{"Filter chats (see)."}, ""},
		{"list of keys", "Filter chats (GCD-25, GCD-26 and OPS-3).", []string{"Filter chats."}, ""},
		{"one bracket only", "Filter chats GCD-25) now.", []string{"Filter chats) now."}, ""},
		{"tracker address", "See https://x.atlassian.net/browse/GCD-25 for details.", []string{"See for details."}, ""},
		{"tracker link", "Filter chats ([ticket](https://jira.example.com/browse/ABC-9)).", []string{"Filter chats (ticket)."}, ""},
		{"other address stays", "Read https://example.com/guide first.", []string{"Read https://example.com/guide first."}, ""},
		{"key of another project", "Related to PROJ-77 and EASY-5.", nil, "still holds PROJ-77, which reads as a ticket key"},
		{"nothing but a key", "GCD-25", nil, "holds nothing but ticket keys"},
	} {
		card := "---\nkey: GCD-25\n---\n## Request\nWhy.\n\n## Changelog line\n" + c.section + "\n\n## Verification\ngo test ./...\n"
		var got []string
		var err error
		for _, e := range cardChangelog([]byte(card)) {
			if internalLine(e) {
				continue
			}
			var line string
			if line, err = userLine("the line", e, keys); err != nil {
				break
			}
			got = append(got, line)
		}
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: %q, %v; want an error with %q", c.name, got, err, c.err)
			}
			continue
		}
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	if got := cardChangelog([]byte("## Request\nno changelog section\n")); got != nil {
		t.Errorf("a card without the section: %q", got)
	}
}

// releaseProject is requestProject with requests GCD-9, GCD-10 and GCD-12
// merged and GCD-11 in review, and the cards of the merged ones committed
// on main, the base; the checkout is on release/v1.3.0, cut from main.
func releaseProject(t *testing.T) (*state.Store, state.Project, string) {
	t.Helper()
	s, p, dir := requestProject(t)
	addRequests(t, s,
		Request{Key: "GCD-10", Title: "Filter chats", Status: RequestMerged, Opened: requestAt},
		Request{Key: "GCD-9", Title: "Search", Status: RequestMerged, Opened: requestAt},
		Request{Key: "GCD-11", Title: "Not yet", Status: RequestInReview, Opened: requestAt},
		Request{Key: "GCD-12", Title: "Refactor", Status: RequestMerged, Opened: requestAt},
	)
	commitCard(t, dir, "GCD-9", "Search finds chats by customer name (GCD-9).")
	commitCard(t, dir, "GCD-10", "- GCD-10: Filter chats by the agent in charge.\n- internal: new index")
	commitCard(t, dir, "GCD-12", "internal")
	writeFile(t, dir, "CHANGELOG.md", "# Changelog\n\n## v1.2.0 — 2026-12-01\n\n- Earlier change.\n")
	run(t, dir, "add", "CHANGELOG.md")
	run(t, dir, "commit", "-q", "-m", "docs: changelog")
	run(t, dir, "switch", "-q", "-c", "release/v1.3.0")
	return s, p, dir
}

func addRequests(t *testing.T, s *state.Store, reqs ...Request) {
	t.Helper()
	if _, err := Update(s, "demo-app", func(r *Record) error {
		r.Requests = append(r.Requests, reqs...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func cardText(key, line string) string {
	return "---\nkey: " + key + "\ntitle: t\n---\n## Request\nWhy.\n\n## Changelog line\n" + line + "\n\n## Verification\ngo test ./...\n"
}

func commitCard(t *testing.T, dir, key, line string) {
	t.Helper()
	writeFile(t, dir, (RequestLayout{}).RequestCardPath(key), cardText(key, line))
	run(t, dir, "add", (RequestLayout{}).RequestCardPath(key))
	run(t, dir, "commit", "-q", "-m", "docs: card of "+key)
}

func releaseNotes(s *state.Store, version string) (ReleaseNoted, error) {
	return ReleaseNotes(context.Background(), s, "demo-app", ReleaseOptions{Version: version, Date: releaseDay, Now: requestAt})
}

func TestReleaseNotes(t *testing.T) {
	s, _, dir := releaseProject(t)
	n, err := releaseNotes(s, "v1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(n.Released, []string{"GCD-9", "GCD-10", "GCD-12"}) || !slices.Equal(n.Internal, []string{"GCD-12"}) ||
		n.Changelog != "CHANGELOG.md" || n.Tool != "" || n.Commit == "" || n.Date != "2026-12-12" {
		t.Fatalf("noted %+v", n)
	}
	changelog := readFile(t, dir, "CHANGELOG.md")
	golden(t, "changelog-release.golden", changelog)
	if strings.Contains(changelog, "GCD-") || strings.Contains(changelog, "index") {
		t.Errorf("the changelog holds a ticket key or an internal line:\n%s", changelog)
	}
	if got := run(t, dir, "show", "--name-only", "--format=%s", "HEAD"); !strings.Contains(got, "docs(changelog): release notes for v1.3.0") ||
		!strings.Contains(got, "CHANGELOG.md") || !strings.Contains(got, BacklogPath) || !strings.Contains(got, SnapshotPath) {
		t.Errorf("release commit:\n%s", got)
	}
	if run(t, dir, "status", "--porcelain") != "" {
		t.Errorf("left changes: %s", run(t, dir, "status", "--porcelain"))
	}
	rec, err := Load(s, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range rec.Requests {
		want := RequestReleased
		if q.Key == "GCD-11" {
			want = RequestInReview
		}
		if q.Status != want {
			t.Errorf("%s is %s, want %s", q.Key, q.Status, want)
		}
	}
	if rec.Pending != 0 {
		t.Errorf("pending = %d after the release commit", rec.Pending)
	}
	backlog := readFile(t, dir, BacklogPath)
	if !strings.Contains(backlog, "| [GCD-10](requests/GCD-10.md) | Filter chats | - | released | - | 2026-12-11 | v1.3.0 (2026-12-12) |") ||
		!strings.Contains(backlog, "| [GCD-11](requests/GCD-11.md) | Not yet | - | in-review | - | 2026-12-11 | - |") {
		t.Errorf("backlog:\n%s", backlog)
	}

	// Nothing is left to release, and a version is released once.
	if _, err := releaseNotes(s, "v1.3.1"); err == nil || !strings.Contains(err.Error(), "no merged request") ||
		!strings.Contains(err.Error(), "becomes merged once the cleanup check of hrk wait or hrk cleanup finds its work branch merged, or, when it was merged where cleanup does not look, with: hrk project request set <KEY> merged --project demo-app") {
		t.Errorf("second release: %v", err)
	}
	addRequests(t, s, Request{Key: "GCD-13", Status: RequestMerged})
	if _, err := releaseNotes(s, "v1.3.0"); err == nil || !strings.Contains(err.Error(), "v1.3.0 of demo-app was released on 2026-12-12") {
		t.Errorf("same version: %v", err)
	}
}

func TestReleaseNotesRefusals(t *testing.T) {
	s, _, dir := releaseProject(t)
	refused := func(what, want string) {
		t.Helper()
		before, head := recordJSON(t, s), run(t, dir, "rev-parse", "HEAD")
		changelog := readFile(t, dir, "CHANGELOG.md")
		_, err := releaseNotes(s, "v1.3.0")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", what, err)
		}
		if recordJSON(t, s) != before || run(t, dir, "rev-parse", "HEAD") != head || readFile(t, dir, "CHANGELOG.md") != changelog {
			t.Errorf("%s changed the record, the changelog or HEAD", what)
		}
	}
	run(t, dir, "switch", "-q", "main")
	refused("on the base branch", "on the base branch main")
	run(t, dir, "switch", "-q", "--detach", "HEAD")
	refused("on a detached HEAD", "detached HEAD")
	run(t, dir, "switch", "-q", "release/v1.3.0")

	writeFile(t, dir, "CHANGELOG.md", "# Changelog\n\nedited by hand\n")
	refused("with local changes", "CHANGELOG.md has local changes")
	run(t, dir, "checkout", "--", "CHANGELOG.md")

	for _, v := range []string{"", "next", "v1 3", "../v1"} {
		if _, err := releaseNotes(s, v); err == nil || !strings.Contains(err.Error(), "--version") {
			t.Errorf("version %q: %v", v, err)
		}
	}

	// A merged request whose card this branch has not committed, even with
	// a line in the working tree, or whose committed card has no line, is
	// named.
	addRequests(t, s, Request{Key: "GCD-20", Status: RequestMerged})
	writeFile(t, dir, (RequestLayout{}).RequestCardPath("GCD-20"), cardText("GCD-20", "Not committed yet."))
	writeFile(t, dir, (RequestLayout{}).RequestCardPath("GCD-21"), "---\nkey: GCD-21\n---\n## Request\nNo line.\n")
	run(t, dir, "add", (RequestLayout{}).RequestCardPath("GCD-21"))
	run(t, dir, "commit", "-q", "-m", "docs: card of GCD-21")
	addRequests(t, s, Request{Key: "GCD-21", Status: RequestMerged})
	refused("a card without the section", "the committed card of merged request(s) GCD-21 has no \"## Changelog line\" section")
	commitCard(t, dir, "GCD-21", "internal")
	refused("a card not committed", "- GCD-20: no branch the kit reads holds handbook/product/requests/GCD-20.md; write it from the skill's card template")

	// A card on the base branch only is merged in.
	run(t, dir, "switch", "-q", "main")
	commitCard(t, dir, "GCD-20", "internal")
	run(t, dir, "switch", "-q", "release/v1.3.0")
	refused("a card on the base only", "- GCD-20: main holds handbook/product/requests/GCD-20.md, this branch does not; merge it into this branch: git -C "+dir+" merge main")
	run(t, dir, "merge", "-q", "main")

	// A card still holding the request or the phase card template's line
	// is refused with its key, never released as a line.
	for _, line := range []string{
		"One sentence for the product's users, or \"internal\" when users see no change.",
		"internal, unless this phase changes what users see: then one sentence for them.",
	} {
		commitCard(t, dir, "GCD-21", line)
		refused("the template line "+line, "the card of merged request(s) GCD-21 still holds the card template's changelog line")
	}
}

func TestReleaseNotesWithTheRepositorysOwnTool(t *testing.T) {
	s, _, dir := releaseProject(t)
	run(t, dir, "switch", "-q", "main")
	values, err := CommittedProcess(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	values[releaseNotesKey] = "pnpm release:prepare"
	data, err := RenderProcess(values)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ProcessPath, string(data))
	run(t, dir, "commit", "-q", "-am", "docs: own release tool")
	head, changelog := run(t, dir, "rev-parse", "HEAD"), readFile(t, dir, "CHANGELOG.md")

	// No file is edited, so it runs on the base branch too.
	n, err := releaseNotes(s, "v1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if n.Tool != "pnpm release:prepare" || n.Changelog != "" || n.Commit != "" ||
		!slices.Equal(n.Lines, []string{"Search finds chats by customer name.", "Filter chats by the agent in charge."}) {
		t.Fatalf("noted %+v", n)
	}
	if run(t, dir, "rev-parse", "HEAD") != head || readFile(t, dir, "CHANGELOG.md") != changelog || run(t, dir, "status", "--porcelain") != "" {
		t.Error("the kit edited the repository of a project with its own release tool")
	}
	rec, err := Load(s, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	if q, _ := findRequest(&rec, "GCD-9"); q.Status != RequestReleased {
		t.Errorf("GCD-9 is %s", q.Status)
	}
	if got := releases(rec)["GCD-10"]; got != "v1.3.0 (2026-12-12)" {
		t.Errorf("release of GCD-10 = %q", got)
	}
}

func TestSyncRequests(t *testing.T) {
	s, _, dir := requestProject(t)
	ctx := context.Background()
	addRequests(t, s,
		Request{Key: "GCD-31", Title: "Later", Status: RequestBacklog, Opened: requestAt},
		Request{Key: "GCD-30", Title: "No", Status: RequestRejected, Opened: requestAt},
		Request{Key: "GCD-32", Title: "Undrafted", Status: RequestBacklog, Opened: requestAt},
		Request{Key: "GCD-33", Title: "In work", Status: RequestInProgress, Opened: requestAt},
	)
	// GCD-31's card waits in its request runner's out folder; GCD-30's is
	// in the checkout already, as the user wrote it.
	tk := requestRunner(t, s, "GCD-31")
	writeFile(t, filepath.Join(s.TaskDir(tk.ID), "out"), "GCD-31.md", cardText("GCD-31", "internal"))
	writeFile(t, dir, (RequestLayout{}).RequestCardPath("GCD-30"), cardText("GCD-30", "internal"))
	writeFile(t, dir, (RequestLayout{}).RequestCardPath("GCD-33"), cardText("GCD-33", "internal"))

	before := recordJSON(t, s)
	head := run(t, dir, "rev-parse", "HEAD")
	if _, err := SyncRequests(ctx, s, "demo-app"); err == nil || !strings.Contains(err.Error(), "on the base branch main") {
		t.Errorf("sync on the base branch: %v", err)
	}
	if run(t, dir, "rev-parse", "HEAD") != head || recordJSON(t, s) != before {
		t.Error("a refused sync changed HEAD or the record")
	}
	if _, err := os.Stat(filepath.Join(dir, (RequestLayout{}).RequestCardPath("GCD-31"))); err == nil {
		t.Error("a refused sync copied a draft card")
	}

	run(t, dir, "switch", "-q", "-c", "chore/GCD-31-backlog")
	// GCD-32 has no card and no draft, so the backlog would link to none.
	if _, err := SyncRequests(ctx, s, "demo-app"); err == nil || !strings.Contains(err.Error(), "request(s) GCD-32 in backlog or rejected have no card") {
		t.Errorf("sync without a card: %v", err)
	}
	if run(t, dir, "rev-parse", "HEAD") != head || recordJSON(t, s) != before {
		t.Error("a sync refused for a missing card changed HEAD or the record")
	}
	if _, err := os.Stat(filepath.Join(dir, (RequestLayout{}).RequestCardPath("GCD-31"))); err == nil {
		t.Error("a sync refused for a missing card copied a draft card")
	}
	writeFile(t, dir, (RequestLayout{}).RequestCardPath("GCD-32"), cardText("GCD-32", "internal"))
	synced, err := SyncRequests(ctx, s, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(synced.Cards, []string{(RequestLayout{}).RequestCardPath("GCD-30"), (RequestLayout{}).RequestCardPath("GCD-31"), (RequestLayout{}).RequestCardPath("GCD-32")}) ||
		!slices.Equal(synced.Copied, []string{(RequestLayout{}).RequestCardPath("GCD-31")}) || synced.Commit == "" {
		t.Fatalf("synced %+v", synced)
	}
	files := run(t, dir, "show", "--name-only", "--format=%s", "HEAD")
	for _, want := range []string{"docs(project): sync requests", (RequestLayout{}).RequestCardPath("GCD-30"), (RequestLayout{}).RequestCardPath("GCD-31"), (RequestLayout{}).RequestCardPath("GCD-32"), BacklogPath, SnapshotPath} {
		if !strings.Contains(files, want) {
			t.Errorf("sync commit lacks %s:\n%s", want, files)
		}
	}
	if strings.Contains(files, "GCD-33") || strings.Contains(files, "original") {
		t.Errorf("sync committed a card of a request with code, or a brief:\n%s", files)
	}
	if backlog := readFile(t, dir, BacklogPath); !strings.Contains(backlog, "| [GCD-31](requests/GCD-31.md) | Later | - | backlog |") {
		t.Errorf("backlog:\n%s", backlog)
	}
	if again, err := SyncRequests(ctx, s, "demo-app"); err != nil || again.Commit != "" {
		t.Errorf("second sync: %+v %v", again, err)
	}
}

func TestSyncRequestsRefusesADraftCardItCannotCommit(t *testing.T) {
	s, _, dir := requestProject(t)
	addRequests(t, s, Request{Key: "GCD-31", Status: RequestBacklog}, Request{Key: "GCD-34", Status: RequestRejected})
	run(t, dir, "switch", "-q", "-c", "chore/backlog")
	tk := requestRunner(t, s, "GCD-31")
	writeFile(t, filepath.Join(s.TaskDir(tk.ID), "out"), "GCD-31.md", cardText("GCD-31", "Call +84 912 345 678 for access."))
	if _, err := SyncRequests(context.Background(), s, "demo-app"); err == nil || !strings.Contains(err.Error(), "contact details") ||
		!strings.Contains(err.Error(), (RequestLayout{}).RequestCardPath("GCD-31")) {
		t.Errorf("draft with a phone: %v", err)
	}
	tk = requestRunner(t, s, "GCD-34")
	writeFile(t, filepath.Join(s.TaskDir(tk.ID), "out"), "GCD-34.md", cardText("GCD-35", "internal"))
	writeFile(t, dir, (RequestLayout{}).RequestCardPath("GCD-31"), cardText("GCD-31", "internal"))
	if _, err := SyncRequests(context.Background(), s, "demo-app"); err == nil || !strings.Contains(err.Error(), `names key "GCD-35"`) {
		t.Errorf("draft of another key: %v", err)
	}
	if got := run(t, dir, "log", "--format=%s", "-1"); strings.Contains(got, "sync requests") {
		t.Error("a refused sync committed")
	}
}

func readFile(t *testing.T, dir, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSyncRequestsAndStartAvoidAnAddAddConflictOnTheCard(t *testing.T) {
	s, p, dir := requestProject(t)
	ctx := context.Background()
	for _, key := range []string{"GCD-40", "GCD-41", "GCD-42"} {
		if _, err := openRequest(s, p, key); err != nil {
			t.Fatal(err)
		}
		tk := requestRunner(t, s, key, "class -> small", "route -> fix")
		writeFile(t, filepath.Join(s.TaskDir(tk.ID), "out"), key+".md", cardText(key, "internal"))
		if _, err := SetRequest(s, "demo-app", RequestMove{Key: key, Status: RequestBacklog, By: "Lan", Now: requestAt}); err != nil {
			t.Fatal(err)
		}
	}
	// GCD-41's card reached main already, and GCD-42 is being started.
	commitCard(t, dir, "GCD-41", "internal")
	if _, err := Update(s, "demo-app", func(r *Record) error {
		q, err := findRequest(r, "GCD-42")
		q.Starting = "token"
		return err
	}); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "switch", "-q", "-c", "chore/GCD-40-backlog", "HEAD~1")
	synced, err := SyncRequests(ctx, s, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(synced.Copied, []string{(RequestLayout{}).RequestCardPath("GCD-40")}) || !slices.Equal(synced.Skipped, []string{
		"GCD-41: main holds its card already; merge main into this branch to get it",
		"GCD-42: being started, so its runner commits its card",
	}) {
		t.Fatalf("synced %+v", synced)
	}

	// Starting GCD-40 while only the side branch commits its card warns
	// how the add/add conflict comes and how to resolve it.
	if _, err := SetRequest(s, "demo-app", RequestMove{Key: "GCD-40", Status: RequestReady, By: "Lan", Now: requestAt}); err != nil {
		t.Fatal(err)
	}
	st, err := startRequest(s, p, "GCD-40")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(st.Notes, func(n string) bool {
		return strings.HasPrefix(n, "warning: branch chore/GCD-40-backlog commits handbook/product/requests/GCD-40.md, as request sync does, and main does not hold it yet") &&
			strings.Contains(n, "git checkout main -- handbook/product/requests/GCD-40.md")
	}) {
		t.Errorf("notes %q", st.Notes)
	}
	// Once main holds the card, nothing is said.
	if w := unmergedCard(ctx, dir, "main", (RequestLayout{}).RequestCardPath("GCD-41")); w != "" {
		t.Errorf("card on main: %q", w)
	}
}

// An epic's missing card points at initiative close while the initiative
// is open, and at a commit by hand, or a copy of its request runner's
// draft, once it is closed.
func TestEpicCardNote(t *testing.T) {
	s := openStore(t)
	rec := Record{
		Initiatives: []Initiative{{Slug: "ai-agent", Epic: "GCD-19"}},
		Requests:    []Request{{Key: "GCD-19", Tasks: []string{"t7"}}},
	}
	if got := epicCardNote(s, rec, "GCD-31", (RequestLayout{}).RequestCardPath("GCD-31")); got != "" {
		t.Errorf("not an epic: %q", got)
	}
	if got := epicCardNote(s, rec, "GCD-19", (RequestLayout{}).RequestCardPath("GCD-19")); got != " (it is the epic of initiative ai-agent: initiative close commits its card, from this checkout or from the draft its request runner left)" {
		t.Errorf("open: %q", got)
	}
	rec.Initiatives[0].Closed = initiativeAt
	want := " (it is the epic of initiative ai-agent, closed already, so no kit command commits its card: commit " + (RequestLayout{}).RequestCardPath("GCD-19") +
		" by hand, or copy it from the request runner's out folder: " + filepath.Join(s.TaskDir("t7"), "out", "GCD-19.md") + ")"
	if got := epicCardNote(s, rec, "GCD-19", (RequestLayout{}).RequestCardPath("GCD-19")); got != want {
		t.Errorf("closed: %q", got)
	}
}
