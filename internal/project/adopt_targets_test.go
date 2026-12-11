package project

import (
	"context"
	"strings"
	"testing"
)

// targetGapsYAML holds a move, a keep the repository does not follow, a
// move that is no process key, a file the repository keeps in place of a
// layout file, a review glob that matches nothing, and a file put off
// for later, which no check asks for yet.
const targetGapsYAML = `gaps:
  - {id: A1, area: branch.base, documented: nothing, actual: PRs target main, evidence: facts, options: [keep], recommended: keep, value: main}
  - {id: A2, area: hooks, documented: a commit-msg hook, actual: no hook, evidence: .husky missing, options: [move, skip], recommended: move, value: commit-msg checks the ticket key}
  - {id: A3, area: release.process, documented: each deploy tags main, actual: no tag, evidence: git tag, options: [keep, move], recommended: keep, value: "target: each deploy tags main"}
  - {id: A4, area: backup, documented: backup before deploy, actual: no backup, evidence: deploy.sh, options: [move, skip], recommended: move, value: back up the database before deploy}
  - {id: A5, area: handbook/product/risks.md, documented: risks, actual: kept in docs/risks.md, evidence: docs/risks.md, options: [keep], recommended: keep, value: docs/risks.md}
  - {id: A6, area: review.paths, documented: nothing, actual: income code, evidence: src, options: [keep], recommended: keep, value: "src/income/**, src/auth/**"}
  - {id: A7, area: files.pr-template, documented: a template, actual: none, evidence: .github, options: [move, skip], recommended: move, value: .github/pull_request_template.md}
`

func TestApplyAdoptionRecordsTargetsAndTheirBacklog(t *testing.T) {
	s, dir := adoptRepo(t)
	ctx := context.Background()
	writeFile(t, dir, "docs/risks.md", "# Risks\n")
	writeFile(t, dir, "src/auth/session.ts", "x\n")
	writeFile(t, dir, HandbookIndex, "# Handbook\n\n- [Process](foundation/process.md)\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "docs: own layout")
	if _, err := ImportGaps(s, "demo-app", []byte(targetGapsYAML), AuditSource{}, adoptedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := decideGaps(s, "", true); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "switch", "-q", "-c", "chore/adopt")

	dry, err := applyAdoption(s, true)
	if err != nil || len(dry.Backlog) != 4 || dry.Backlog[0].ID != "" {
		t.Fatalf("dry run: %+v %v", dry.Backlog, err)
	}
	a, err := applyAdoption(s, false)
	if err != nil {
		t.Fatal(err)
	}
	values, err := CommittedProcess(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"hooks":           "target: commit-msg checks the ticket key; not in place yet",
		"release.process": "target: each deploy tags main; not in place yet",
		"branch.base":     "main",
	} {
		if values[key] != want {
			t.Errorf("%s = %q, want %q", key, values[key], want)
		}
	}
	var texts []string
	for _, b := range load(t, s).Backlog {
		texts = append(texts, b.ID+" "+b.Text)
	}
	want := []string{
		"B1 adoption gap A2 (hooks): commit-msg checks the ticket key; not in place yet",
		"B2 adoption gap A3 (release.process): each deploy tags main; not in place yet",
		"B3 adoption gap A4 (backup): back up the database before deploy; not in place yet",
		"B4 adoption gap A7 (files.pr-template): .github/pull_request_template.md; not in place yet",
	}
	if strings.Join(texts, "\n") != strings.Join(want, "\n") || len(a.Backlog) != 4 {
		t.Errorf("backlog:\n%s", strings.Join(texts, "\n"))
	}

	// The repository's own risks file stands in for the layout's: no
	// duplicate, and the files added are linked from the index.
	if ok, _ := exists(dir, "handbook/product/risks.md"); ok {
		t.Error("handbook apply duplicated the risks file the adoption kept")
	}
	index := run(t, dir, "show", "HEAD:"+HandbookIndex)
	if !strings.Contains(index, "## Standard layout files\n") || !strings.Contains(index, "(foundation/architecture.md)") || strings.Contains(index, "(product/risks.md)") {
		t.Errorf("index:\n%s", index)
	}
	if strings.Join(a.Mismatches, "\n") != "review.paths glob src/income/** matches no file at HEAD" {
		t.Errorf("mismatches: %q", a.Mismatches)
	}

	// Running it again adds no backlog item twice.
	if a, err := applyAdoption(s, false); err != nil || len(a.Backlog) != 0 || len(load(t, s).Backlog) != 4 {
		t.Errorf("apply again: %+v %v", a.Backlog, err)
	}

	// A second audit numbers its gaps anew: the items of the first one's
	// targets are superseded, and its own target gets an item.
	second := "gaps:\n  - {id: A1, area: hooks, documented: a commit-msg hook, actual: no hook, evidence: .husky missing, options: [move, skip], recommended: move, value: commit-msg checks the ticket key}\n"
	if _, err := ImportGaps(s, "demo-app", []byte(second), AuditSource{}, adoptedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := decideGaps(s, "", true); err != nil {
		t.Fatal(err)
	}
	if dry, err := applyAdoption(s, true); err != nil || strings.Join(dry.Superseded, ",") != "B1,B2,B3,B4" || len(load(t, s).Backlog) != 4 {
		t.Fatalf("dry run after a second audit: %+v %v", dry, err)
	}
	a, err = applyAdoption(s, false)
	if err != nil || strings.Join(a.Superseded, ",") != "B1,B2,B3,B4" || len(a.Backlog) != 1 {
		t.Fatalf("apply after a second audit: %+v %v", a, err)
	}
	texts = nil
	for _, b := range load(t, s).Backlog {
		texts = append(texts, b.ID+" "+b.Status)
	}
	if strings.Join(texts, ",") != "B1 superseded,B2 superseded,B3 superseded,B4 superseded,B5 open" {
		t.Errorf("backlog after a second audit: %v", texts)
	}
}

func TestGapWarnings(t *testing.T) {
	gaps, err := ParseGaps([]byte(targetGapsYAML))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(GapWarnings(gaps), "\n")
	if !strings.Contains(got, "A5 handbook/product/risks.md recommends keep while the docs and the repository differ") ||
		strings.Contains(got, "A1 ") || strings.Contains(got, "A3 ") || strings.Contains(got, "all ") {
		t.Errorf("warnings:\n%s", got)
	}
	for i := range gaps {
		gaps[i].Recommended, gaps[i].Proposed = GapKeep, ""
	}
	if got := strings.Join(GapWarnings(gaps), "\n"); !strings.Contains(got, "the audit recommends keep for all 6 gaps") {
		t.Errorf("all keep:\n%s", got)
	}
}

// A glob in the evidence is checked against the files it matches, and a
// README several sections cite does not stale a section whose own
// evidence did not change.
func TestCheckAsBuiltGlobsAndSharedDocs(t *testing.T) {
	dir := newRepo(t)
	ctx := context.Background()
	writeFile(t, dir, "drizzle/0003_users.sql", "create table users;\n")
	writeFile(t, dir, "README.md", "# Demo\n")
	writeFile(t, dir, "src/orders.ts", "pay()\n")
	writeFile(t, dir, "src/users.ts", "list()\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "code")
	built := run(t, dir, "rev-parse", "HEAD")
	writeFile(t, dir, AsBuiltPath, "---\nbuilt-on: "+built+"\n---\n# As built\n\n"+
		"## Users\n- Stored in a table. Evidence: `drizzle/0003_*.sql`, `src/users.ts`, `README.md`\n"+
		"## Orders\n- Paid by card. Evidence: `src/orders.ts`, `README.md`\n"+
		"## Setup\n- See the readme. Evidence: `README.md`\n"+
		"## Exports\n- CSV. Evidence: `src/export_*.ts`\n")
	run(t, dir, "add", AsBuiltPath)
	run(t, dir, "commit", "-q", "-m", "docs: as built")

	st, err := CheckAsBuilt(ctx, dir)
	if err != nil || len(st.Stale) != 0 || strings.Join(st.Current, ",") != "Users,Orders,Setup" ||
		len(st.Missing) != 1 || st.Missing[0].Files[0] != "src/export_*.ts (the glob matches no file)" {
		t.Fatalf("fresh: %+v %v", st, err)
	}
	writeFile(t, dir, "drizzle/0004_orders.sql", "create table orders;\n")
	writeFile(t, dir, "README.md", "# Demo\n\nRun it.\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "orders table and readme")
	st, err = CheckAsBuilt(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	// The glob matches nothing new under its own pattern, so Users stays
	// current on its own evidence; the README change marks Setup, which
	// cites nothing narrower, and only notes Users and Orders.
	if titles := strings.Join(st.StaleTitles(), ","); titles != "Setup" || len(st.Shared) != 2 || strings.Join(st.Current, ",") != "Users,Orders" {
		t.Errorf("after a README change: stale %s, shared %+v, current %v", titles, st.Shared, st.Current)
	}
	writeFile(t, dir, "drizzle/0003_users.sql", "create table users (id int);\n")
	run(t, dir, "commit", "-q", "-am", "users table")
	st, err = CheckAsBuilt(ctx, dir)
	if err != nil || !strings.Contains(strings.Join(st.Lines(), "\n"), "## Users: README.md changed in") || !strings.Contains(strings.Join(st.Lines(), "\n"), "drizzle/0003_*.sql changed in") {
		t.Errorf("after a change the glob matches: %v %v", st.Lines(), err)
	}
	if !st.Merged {
		t.Errorf("changes on the base are merged already: %+v", st)
	}
}

// Route folders such as Next.js's [locale] and SvelteKit's [slug] are
// names, not glob classes: evidence citing them stales its section, a
// review glob under them matches, and a [ path no file has literally is
// read as a glob.
func TestBracketPathsAreNames(t *testing.T) {
	dir := newRepo(t)
	ctx := context.Background()
	writeFile(t, dir, "src/app/[locale]/page.tsx", "page\n")
	writeFile(t, dir, "src/routes/[slug]/+page.svelte", "slug\n")
	writeFile(t, dir, "src/b.ts", "b\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "routes")
	writeFile(t, dir, AsBuiltPath, "---\nbuilt-on: "+run(t, dir, "rev-parse", "HEAD")+"\n---\n# As built\n\n"+
		"## Pages\n- Localised. Evidence: `src/app/[locale]/page.tsx`\n"+
		"## Posts\n- By slug. Evidence: `src/routes/[slug]/**`\n"+
		"## Letters\n- One file. Evidence: `src/[ab].ts`\n")
	run(t, dir, "add", AsBuiltPath)
	run(t, dir, "commit", "-q", "-m", "docs: as built")
	if st, err := CheckAsBuilt(ctx, dir); err != nil || len(st.Missing) != 0 || strings.Join(st.Current, ",") != "Pages,Posts,Letters" {
		t.Fatalf("fresh: %+v %v", st, err)
	}
	writeFile(t, dir, "src/app/[locale]/page.tsx", "page 2\n")
	writeFile(t, dir, "src/routes/[slug]/+page.svelte", "slug 2\n")
	writeFile(t, dir, "src/b.ts", "b 2\n")
	run(t, dir, "commit", "-q", "-am", "change the routes")
	st, err := CheckAsBuilt(ctx, dir)
	if err != nil || strings.Join(st.StaleTitles(), ",") != "Pages,Posts,Letters" {
		t.Fatalf("after a change: %v %v", st.Lines(), err)
	}
	if lines := strings.Join(st.Lines(), "\n"); !strings.Contains(lines, "src/routes/[slug]/** changed in") || !strings.Contains(lines, "src/app/[locale]/page.tsx changed in") {
		t.Errorf("lines: %s", lines)
	}
	wrong, err := PathMismatches(ctx, dir, map[string]string{"review.paths": "src/app/[locale]/**, src/routes/[slug]/+page.svelte"}, Record{})
	if err != nil || len(wrong) != 0 {
		t.Errorf("review paths under route folders: %v %v", wrong, err)
	}
}
