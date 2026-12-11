package project

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// gapsYAML is a gaps file as the audit runner writes it: A1 for the user,
// A2 about a process key, A3 recommended skip.
const gapsYAML = `gaps:
  - id: A1
    area: release.process
    documented: release/M<n> branches with tags
    actual: |
      PRs merge into master and
      deploy-live.sh pulls master on the server
    evidence: handbook/foundation/process.md:12; git tag -l is empty
    options: [keep, move]
    recommended: keep
    value: PR into master, deploy with deploy-live.sh; each deploy is a release
    human: true
  - id: A2
    area: branch.base
    documented: nothing
    actual: PRs target master
    evidence: "facts: origin/HEAD -> origin/master"
    options: [keep, skip]
    recommended: keep
    value: master
    human: false
  - id: A3
    area: files.pr-template
    documented: nothing
    actual: no pull request template
    evidence: "facts: docs"
    options: [move, skip]
    recommended: skip
    value: ""
    human: false
`

func TestParseGaps(t *testing.T) {
	gaps, err := ParseGaps([]byte(gapsYAML))
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 3 || gaps[0].ID != "A1" || !gaps[0].Human || gaps[1].Proposed != "master" || gaps[1].Value != "" || gaps[2].Recommended != GapSkip {
		t.Fatalf("gaps = %+v", gaps)
	}
	if got := gaps[0].Actual; got != "PRs merge into master and deploy-live.sh pulls master on the server" {
		t.Errorf("text is not one line: %q", got)
	}
	if gaps[0].Choice != "" || !gaps[0].At.IsZero() {
		t.Errorf("an imported gap is decided: %+v", gaps[0])
	}
	if got, err := ParseGaps([]byte("gaps: []\n")); err != nil || len(got) != 0 {
		t.Errorf("no gaps: %v %v", got, err)
	}

	many := "gaps:\n"
	for i := range maxGaps + 1 {
		many += fmt.Sprintf("  - {id: A%d, area: x, documented: x, actual: x, evidence: x, options: [keep], recommended: keep}\n", i+1)
	}
	for _, c := range []struct{ name, doc, want string }{
		{"a decision in the file", strings.Replace(gapsYAML, "    human: false\n", "    human: false\n    choice: keep\n", 1), "field choice not found"},
		{"unknown top key", "gaps: []\nnotes: x\n", "field notes not found"},
		{"bad id", strings.Replace(gapsYAML, "id: A2", "id: gap-2", 1), `gap id "gap-2"`},
		{"id twice", strings.Replace(gapsYAML, "id: A2", "id: A1", 1), "gap A1 is given twice"},
		{"no options", strings.Replace(gapsYAML, "options: [keep, skip]", "options: []", 1), "A2 has no options"},
		{"unknown option", strings.Replace(gapsYAML, "options: [keep, skip]", "options: [keep, standardise]", 1), `A2 option "standardise"`},
		{"option twice", strings.Replace(gapsYAML, "options: [keep, skip]", "options: [keep, keep]", 1), "A2 lists option keep twice"},
		{"recommendation not offered", strings.Replace(gapsYAML, "options: [move, skip]", "options: [move, keep]", 1), `A3 recommends "skip"`},
		{"skip with a value", strings.Replace(gapsYAML, "    value: \"\"\n", "    value: none\n", 1), "A3 recommends skip, which records no value"},
		{"no evidence", strings.Replace(gapsYAML, `evidence: "facts: docs"`, `evidence: ""`, 1), "A3 has no evidence"},
		{"too long", strings.Replace(gapsYAML, "documented: nothing\n    actual: PRs", "documented: "+strings.Repeat("x", 301)+"\n    actual: PRs", 1), "A2 documented is longer than 300"},
		{"long area", strings.Replace(gapsYAML, "area: branch.base", "area: "+strings.Repeat("x", 61), 1), "A2 area is longer than 60"},
		{"secret in the evidence", strings.Replace(gapsYAML, `evidence: "facts: docs"`, `evidence: "deploy uses token=hunter2hunter2"`, 1), "A3 evidence looks like it holds a secret"},
		{"secret in the value", strings.Replace(gapsYAML, "value: master", "value: https://ci:hunter2hunter2@example.com/x", 1), "the value of A2"},
		{"value the process key refuses", strings.Replace(gapsYAML, "value: master", "value: origin/master", 1), "the value of A2: branch.base"},
		{"too many", many, "more than 50"},
		{"a second document", gapsYAML + "---\ngaps: []\n", "more than one YAML document"},
		{"control character in the text", strings.Replace(gapsYAML, "area: branch.base", `area: "x\e[31mRED"`, 1), "A2 area holds a control character"},
		{"control character in the value", strings.Replace(gapsYAML, "value: master", `value: "v\0\a"`, 1), "the value of A2 holds a control character"},
	} {
		_, err := ParseGaps([]byte(c.doc))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: the error echoes the secret: %v", c.name, err)
		}
	}
}

func TestParseGapDecisions(t *testing.T) {
	got, err := ParseGapDecisions("# the user's answers\n\nA1 keep \"PR into \\\"master\\\"\"\nA2   move   main branch  \nB12 skip\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []GapDecision{
		{ID: "A1", Choice: GapKeep, Value: `PR into "master"`, HasValue: true},
		{ID: "A2", Choice: GapMove, Value: "main branch", HasValue: true},
		{ID: "B12", Choice: GapSkip},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("decisions = %+v, want %+v", got, want)
	}
	if got, err := ParseGapDecisions(`A1 keep ""`); err != nil || len(got) != 1 || !got[0].HasValue || got[0].Value != "" {
		t.Errorf("an empty quoted value: %+v %v", got, err)
	}
	for _, c := range []struct{ text, want string }{
		{"A1", "line 1: want <gap>"},
		{"a1 keep", `line 1: "a1" is not a gap id`},
		{"A1 adopt", `line 1: A1 "adopt": want keep, move, skip`},
		{"A1 keep\nA1 move", "line 2: A1 is decided twice"},
		{`A1 keep "unclosed`, "line 1: the value of A1 is not one quoted string"},
		{`A1 keep "a" b`, "line 1: the value of A1 is not one quoted string"},
		{`A1 keep "a\x1b[2Jb"`, "line 1: the value of A1 holds a control character"},
		{"A1 keep a\x1b[2Jb", "line 1 holds a control character"},
	} {
		if _, err := ParseGapDecisions(c.text); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: err = %v, want %q", c.text, err, c.want)
		}
	}
}

// gapStore is a store holding demo-app, a project that is not live.
func gapStore(t *testing.T) *state.Store {
	t.Helper()
	s := openStore(t)
	if err := Save(s, NewRecord("demo-app")); err != nil {
		t.Fatal(err)
	}
	return s
}

func decideGaps(s *state.Store, text string, accept bool) (DecidedGaps, error) {
	d, err := ParseGapDecisions(text)
	if err != nil {
		return DecidedGaps{}, err
	}
	return DecideGaps(s, "demo-app", d, accept, adoptedAt)
}

func gapByID(t *testing.T, rec Record, id string) Gap {
	t.Helper()
	for _, g := range rec.Adoption.Gaps {
		if g.ID == id {
			return g
		}
	}
	t.Fatalf("no gap %s in %+v", id, rec.Adoption)
	return Gap{}
}

func TestImportAndDecideGaps(t *testing.T) {
	s := gapStore(t)
	if _, err := decideGaps(s, "A1 keep", false); err == nil || !strings.Contains(err.Error(), "holds no adoption gaps") ||
		!strings.Contains(err.Error(), "--import-gaps") {
		t.Fatalf("decide before the import: %v", err)
	}
	if _, err := DecideGaps(s, "demo-app", nil, false, adoptedAt); err == nil || !strings.Contains(err.Error(), "--accept-recommended") {
		t.Fatalf("decide nothing: %v", err)
	}
	done, err := ImportGaps(s, "demo-app", []byte(gapsYAML), AuditSource{}, adoptedAt)
	if err != nil || len(done.Gaps) != 3 || done.Kept != 0 {
		t.Fatalf("import: %+v %v", done, err)
	}
	rec := load(t, s)
	if rec.Live() || rec.Adoption == nil || !rec.Adoption.Imported.Equal(adoptedAt) || rec.Adoption.Commit != "" || rec.Pending != 1 {
		t.Fatalf("record after the import: %+v %+v", rec, rec.Adoption)
	}
	if last := rec.Decisions[len(rec.Decisions)-1].Text; last != "imported 3 adoption gap(s) from the audit, 1 for the user to decide" {
		t.Errorf("decision entry: %q", last)
	}
	if open := UndecidedGaps(rec); len(open) != 3 || open[0].ID != "A1" {
		t.Errorf("undecided = %+v", open)
	}

	// The recommended options are not taken while a gap for the user is
	// undecided, and a refused input records nothing, even its good lines.
	before := recordJSON(t, s)
	for _, c := range []struct {
		text   string
		accept bool
		want   string
	}{
		{"", true, "gap(s) A1 are for the user to decide"},
		{"A2 keep", true, "gap(s) A1 are for the user"},
		{"A1 keep\nA9 keep", false, "demo-app has no gap A9: want one of A1, A2, A3"},
		{"A1 keep\nA3 keep", false, "A3 offers move, skip, not keep"},
		{"A1 keep\nA3 skip \"later\"", false, "A3: skip records no value"},
		{"A1 keep \"token=hunter2hunter2\"", false, "the value of A1: release.process looks like it holds a secret"},
		{"A2 keep \"origin/master\"", false, "the value of A2: branch.base"},
		{"A1 move \"" + strings.Repeat("x", 301) + "\"", false, "longer than 300"},
	} {
		if _, err := decideGaps(s, c.text, c.accept); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q accept=%v: err = %v, want %q", c.text, c.accept, err, c.want)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the error echoes the secret: %v", err)
		}
		if got := recordJSON(t, s); got != before {
			t.Fatalf("%q changed the record:\n%s", c.text, got)
		}
	}

	// The recommended option without a value takes the audit's; another
	// option takes the value given, else none.
	d, err := decideGaps(s, "A1 keep\nA2 skip", false)
	if err != nil || len(d.Decided) != 2 || len(d.Accepted) != 0 || len(d.Undecided) != 1 || d.Undecided[0].ID != "A3" {
		t.Fatalf("decide: %+v %v", d, err)
	}
	rec = load(t, s)
	if g := gapByID(t, rec, "A1"); g.Choice != GapKeep || g.Value != "PR into master, deploy with deploy-live.sh; each deploy is a release" || !g.At.Equal(adoptedAt) {
		t.Errorf("A1 = %+v", g)
	}
	if g := gapByID(t, rec, "A2"); g.Choice != GapSkip || g.Value != "" {
		t.Errorf("A2 = %+v", g)
	}
	if last := rec.Decisions[len(rec.Decisions)-1].Text; last != "adoption gaps decided: A1 keep, A2 skip" {
		t.Errorf("decision entry: %q", last)
	}
	// A decision can be changed, with a value of the user's.
	if _, err := decideGaps(s, `A2 keep "main"`, false); err != nil {
		t.Fatal(err)
	}
	if g := gapByID(t, load(t, s), "A2"); g.Choice != GapKeep || g.Value != "main" {
		t.Errorf("A2 changed = %+v", g)
	}

	// Moving away from the recommendation and back again without a value
	// records the audit's proposal again, which no decision overwrites.
	if _, err := decideGaps(s, "A1 move", false); err != nil {
		t.Fatal(err)
	}
	if g := gapByID(t, load(t, s), "A1"); g.Choice != GapMove || g.Value != "" || g.Proposed == "" {
		t.Errorf("A1 moved = %+v", g)
	}
	if _, err := decideGaps(s, "A1 keep", false); err != nil {
		t.Fatal(err)
	}
	proposal := "PR into master, deploy with deploy-live.sh; each deploy is a release"
	if g := gapByID(t, load(t, s), "A1"); g.Choice != GapKeep || g.Value != proposal || g.Proposed != proposal {
		t.Errorf("A1 kept again = %+v", g)
	}
	// An empty value records nothing for the gap, and the proposal stays.
	if _, err := decideGaps(s, `A1 keep ""`, false); err != nil {
		t.Fatal(err)
	}
	if g := gapByID(t, load(t, s), "A1"); g.Choice != GapKeep || g.Value != "" || g.Proposed != proposal {
		t.Errorf("A1 kept with nothing to record = %+v", g)
	}
	// A re-import keeps that decision and its empty value, and the
	// proposal it holds stays the audit's.
	if done, err := ImportGaps(s, "demo-app", []byte(gapsYAML), AuditSource{}, adoptedAt); err != nil || done.Kept != 2 {
		t.Fatalf("re-import: %+v %v", done, err)
	}
	if g := gapByID(t, load(t, s), "A1"); g.Choice != GapKeep || g.Value != "" || g.Proposed != proposal {
		t.Errorf("A1 after a re-import = %+v", g)
	}
	if _, err := decideGaps(s, "A1 keep", false); err != nil {
		t.Fatal(err)
	}
	if g := gapByID(t, load(t, s), "A1"); g.Value != proposal {
		t.Errorf("A1 kept after a re-import = %+v", g)
	}

	// With every gap for the user decided, the rest takes its recommended
	// option and the audit's value.
	if d, err = decideGaps(s, "", true); err != nil || len(d.Accepted) != 1 || d.Accepted[0].ID != "A3" || len(d.Undecided) != 0 {
		t.Fatalf("accept: %+v %v", d, err)
	}
	rec = load(t, s)
	if g := gapByID(t, rec, "A3"); g.Choice != GapSkip || g.Value != "" {
		t.Errorf("A3 accepted = %+v", g)
	}
	if last := rec.Decisions[len(rec.Decisions)-1].Text; last != "adoption gaps decided; recommended option accepted for A3" {
		t.Errorf("decision entry: %q", last)
	}
	pending := rec.Pending
	if d, err = decideGaps(s, "", true); err != nil || len(d.Accepted)+len(d.Decided) != 0 || load(t, s).Pending != pending {
		t.Errorf("accept with nothing left: %+v %v", d, err)
	}

	// A new import keeps the decisions of gaps it holds unchanged and
	// drops those of changed ones.
	changed := strings.Replace(gapsYAML, "actual: no pull request template", "actual: a template nobody uses", 1)
	if done, err = ImportGaps(s, "demo-app", []byte(changed), AuditSource{}, adoptedAt.Add(time.Hour)); err != nil || done.Kept != 2 {
		t.Fatalf("second import: %+v %v", done, err)
	}
	rec = load(t, s)
	if g := gapByID(t, rec, "A2"); g.Choice != GapKeep || g.Value != "main" {
		t.Errorf("A2 after a new import = %+v", g)
	}
	if g := gapByID(t, rec, "A3"); g.Choice != "" || !g.At.IsZero() {
		t.Errorf("A3 changed but kept its decision: %+v", g)
	}
}

func TestGapsRefusedOnALiveProject(t *testing.T) {
	s := openStore(t)
	rec := NewRecord("demo-app")
	rec.Mode, rec.Adoption = ModeLive, &Adoption{Commit: "abc123", At: adoptedAt}
	if err := Save(s, rec); err != nil {
		t.Fatal(err)
	}
	// Only a refused decision says how to correct a value.
	hint := "correct a recorded value with: hrk project adopt decide demo-app --stdin --by <who>"
	if _, err := ImportGaps(s, "demo-app", []byte(gapsYAML), AuditSource{}, adoptedAt); err == nil || !strings.Contains(err.Error(), "demo-app is a live project already") ||
		strings.Contains(err.Error(), hint) {
		t.Errorf("import on a live project: %v", err)
	}
	if _, err := decideGaps(s, "A1 keep", false); err == nil || !strings.Contains(err.Error(), "demo-app is a live project already") ||
		!strings.Contains(err.Error(), hint) {
		t.Errorf("decide on a live project: %v", err)
	}
}

func TestRecordValidatesGaps(t *testing.T) {
	gaps, err := ParseGaps([]byte(gapsYAML))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		mutate func(*Record)
		want   string
	}{
		{"commit before going live", func(r *Record) { r.Adoption.Commit = "abc" }, "records no adoption commit or time"},
		{"choice not offered", func(r *Record) { r.Adoption.Gaps[2].Choice, r.Adoption.Gaps[2].At = GapKeep, adoptedAt }, `A3 is decided "keep"`},
		{"choice without a time", func(r *Record) { r.Adoption.Gaps[0].Choice = GapKeep }, "A1 is decided with no time"},
		{"time without a choice", func(r *Record) { r.Adoption.Gaps[0].At = adoptedAt }, "A1 has a decision time but no choice"},
		{"skip with a value", func(r *Record) {
			r.Adoption.Gaps[1].Choice, r.Adoption.Gaps[1].Value, r.Adoption.Gaps[1].At = GapSkip, "master", adoptedAt
		}, "A2 is skipped, which records no value"},
		{"value without a choice", func(r *Record) { r.Adoption.Gaps[1].Value = "master" }, "A2 has a value but no choice"},
		{"proposal for a recommended skip", func(r *Record) { r.Adoption.Gaps[2].Proposed = "x" }, "A3 recommends skip"},
		{"live with a gap undecided", func(r *Record) {
			r.Mode, r.Adoption.Commit, r.Adoption.At = ModeLive, "abc", adoptedAt
		}, "a live project has no undecided adoption gap, but A1 is undecided"},
	} {
		rec := NewRecord("demo-app")
		rec.Adoption = &Adoption{Imported: adoptedAt, Gaps: append([]Gap(nil), gaps...)}
		if err := rec.Validate(); err != nil {
			t.Fatalf("an adoption under way: %v", err)
		}
		c.mutate(&rec)
		if err := rec.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
}

// A version 5 record is read as it is and written back as the current
// version, and a record holding an adoption under way round-trips through
// both the kit's record and the committed snapshot.
func TestRecordVersion6RoundTripsAnAdoptionUnderWay(t *testing.T) {
	s := gapStore(t)
	file := filepath.Join(s.ProjectDir("demo-app"), "record.json")
	v5 := `{"manifestVersion": 5, "name": "demo-app", "type": "cli", "track": "standard", "team": "small", "tagFormat": "v0.{N}.0", "parallelWarning": 3}`
	if err := os.WriteFile(file, []byte(v5), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := load(t, s); rec.ManifestVersion != 5 || rec.Adoption != nil {
		t.Fatalf("version 5 record: %+v", rec)
	}
	if _, err := ImportGaps(s, "demo-app", []byte(gapsYAML), AuditSource{}, adoptedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := decideGaps(s, "A1 move \"release/<date> branches\"", false); err != nil {
		t.Fatal(err)
	}
	rec := load(t, s)
	if rec.ManifestVersion != ManifestVersion || len(rec.Adoption.Gaps) != 3 {
		t.Fatalf("record after the import: %+v", rec)
	}
	data, err := Render(rec, SnapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "commit:") || !strings.Contains(string(data), "- A1 release.process: move, release/<date> branches\n- A2 branch.base: - (undecided)\n") {
		t.Errorf("snapshot of an adoption under way:\n%s", data)
	}
	got, err := ParseSnapshot(data)
	if err != nil {
		t.Fatal(err)
	}
	// The audit's own text stays in the kit's record.
	rec.Pending = 0
	rec = neutralRecord(rec)
	if !same(got, rec) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got.Adoption, rec.Adoption)
	}
}

// auditTask creates a task of the adopt-audit stage of demo-app.
func auditTask(t *testing.T, s *state.Store, status task.Status, outputs ...string) *task.Task {
	t.Helper()
	tk := &task.Task{
		Kind: "report", Agent: "claude", Title: "audit", Owner: task.ProjectOwner("demo-app"), Project: "demo-app",
		Stage: AdoptAuditStage, Gate: task.GateAuto, Status: status, Outputs: outputs,
	}
	if err := s.Create(tk); err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestAdoptFinishNeedsTheGapsImportedAndDecided(t *testing.T) {
	s, dir := adoptRepo(t)
	commitChecklistFiles(t, dir, TeamSolo)
	run(t, dir, "switch", "-q", "-c", "chore/adopt")

	// An audit at work holds finish, as a stage a live project refuses.
	audit := auditTask(t, s, task.Running)
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "runner "+audit.ID+" (stage adopt-audit)") {
		t.Fatalf("finish with the audit at work: %v", err)
	}
	// A done audit whose gaps are not imported holds it too.
	gapsPath := filepath.Join(t.TempDir(), GapsFile)
	if _, err := s.Update(audit.ID, func(x *task.Task) error {
		x.Status, x.FinishedAt, x.Outputs = task.Done, adoptedAt, []string{"/out/audit.md", gapsPath}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "the adoption audit "+audit.ID+" of demo-app is done, but its gaps are not imported") ||
		!strings.Contains(err.Error(), "hrk project adopt decide demo-app --import-gaps "+gapsPath) {
		t.Fatalf("finish before the import: %v", err)
	}

	// A file imported from no audit task, or from the audit before its
	// latest report, leaves it pending.
	if _, err := ImportGaps(s, "demo-app", []byte(gapsYAML), AuditSource{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "its gaps are not imported") {
		t.Fatalf("finish after importing a file of no audit: %v", err)
	}
	if _, err := ImportGaps(s, "demo-app", []byte(gapsYAML), AuditSource{Task: audit.ID, Report: adoptedAt}, time.Now()); err != nil {
		t.Fatal(err)
	}
	before := recordJSON(t, s)
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "demo-app has 3 undecided adoption gap(s) (A1*, A2, A3)") ||
		!strings.Contains(err.Error(), "ask the user to decide the gaps that are theirs (A1)") {
		t.Fatalf("finish with a gap for the user undecided: %v", err)
	}
	if _, err := decideGaps(s, "A1 keep", false); err != nil {
		t.Fatal(err)
	}
	if _, err := adoptFinish(s); err == nil || !strings.Contains(err.Error(), "2 undecided adoption gap(s) (A2, A3)") ||
		!strings.Contains(err.Error(), "--accept-recommended") {
		t.Fatalf("finish with gaps undecided: %v", err)
	}
	if got := recordJSON(t, s); got == before {
		t.Fatal("the decision was not recorded")
	}
	if _, err := decideGaps(s, "", true); err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(run(t, dir, "merge-base", "HEAD", "origin/main")) // the commit of the base it builds on
	if _, err := adoptFinish(s); err != nil {
		t.Fatal(err)
	}
	rec := load(t, s)
	if !rec.Live() || rec.Adoption.Commit != head || len(rec.Adoption.Gaps) != 3 || gapByID(t, rec, "A1").Choice != GapKeep {
		t.Fatalf("live record: %+v", rec.Adoption)
	}
	snapshot := run(t, dir, "show", "HEAD:"+SnapshotPath)
	if !strings.Contains(snapshot, "## Adoption gaps") || !strings.Contains(snapshot, "choice: keep") {
		t.Errorf("committed snapshot:\n%s", snapshot)
	}
	// A later audit is refused on the live project.
	if err := CheckRequires(context.Background(), dir, rec, mustStage(t, AdoptAuditStage)); err == nil || !strings.Contains(err.Error(), "demo-app is a live project") {
		t.Errorf("an audit of a live project: %v", err)
	}
}

func TestPendingAudit(t *testing.T) {
	s := gapStore(t)
	rec := load(t, s)
	tasks := func() []*task.Task {
		list, err := s.List()
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	if PendingAudit(rec, tasks()) != nil {
		t.Fatal("pending audit without any")
	}
	failed := auditTask(t, s, task.Failed)
	if PendingAudit(rec, tasks()) != nil {
		t.Fatalf("failed audit %s is pending", failed.ID)
	}
	first := time.Date(2026, 12, 11, 5, 0, 0, 0, time.UTC)
	done := auditTask(t, s, task.Done, "/x/audit.md", "/x/gaps.yaml")
	setFinished := func(id string, status task.Status, at time.Time) {
		t.Helper()
		if _, err := s.Update(id, func(x *task.Task) error { x.Status, x.FinishedAt = status, at; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	setFinished(done.ID, task.Done, first)
	if got := PendingAudit(rec, tasks()); got == nil || got.ID != done.ID || AuditGapsPath(got) != "/x/gaps.yaml" {
		t.Fatalf("pending = %+v", got)
	}
	rec.Adoption = &Adoption{Imported: first.Add(time.Hour), AuditTask: done.ID, AuditReport: first}
	if PendingAudit(rec, tasks()) != nil {
		t.Fatal("an imported audit is pending")
	}

	// A revision sent to the kept runner, then a new done report: the
	// import of the first report no longer covers it, though it came
	// after the task was created.
	setFinished(done.ID, task.Running, time.Time{})
	if PendingAudit(rec, tasks()) != nil {
		t.Fatal("an audit at work is pending")
	}
	setFinished(done.ID, task.Done, first.Add(2*time.Hour))
	if got := PendingAudit(rec, tasks()); got == nil || got.ID != done.ID {
		t.Fatalf("a revised audit is not pending: %+v", got)
	}
	rec.Adoption.AuditReport = first.Add(2 * time.Hour)
	if PendingAudit(rec, tasks()) != nil {
		t.Fatal("the revised audit, imported, is pending")
	}

	// A second audit: importing the first one's file while it runs does
	// not cover it once it is done.
	again := auditTask(t, s, task.Running)
	rec.Adoption = &Adoption{Imported: first.Add(3 * time.Hour), AuditTask: done.ID, AuditReport: first.Add(2 * time.Hour)}
	setFinished(again.ID, task.Done, first.Add(4*time.Hour))
	if got := PendingAudit(rec, tasks()); got == nil || got.ID != again.ID || AuditGapsPath(got) != "" {
		t.Fatalf("the second audit is not pending: %+v", got)
	}
}

func TestAuditTaskFor(t *testing.T) {
	s := gapStore(t)
	audit := auditTask(t, s, task.Done)
	out := filepath.Join(s.TaskDir(audit.ID), "out")
	if err := os.MkdirAll(out, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(out, GapsFile)
	if err := os.WriteFile(file, []byte(gapsYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := AuditTaskFor(s, "demo-app", file); err != nil || got == nil || got.ID != audit.ID {
		t.Errorf("file in the out folder: %+v %v", got, err)
	}
	elsewhere := filepath.Join(t.TempDir(), GapsFile)
	if got, err := AuditTaskFor(s, "demo-app", elsewhere); err != nil || got != nil {
		t.Errorf("file of no audit: %+v %v", got, err)
	}
	named := auditTask(t, s, task.Done, elsewhere)
	if got, err := AuditTaskFor(s, "demo-app", elsewhere); err != nil || got == nil || got.ID != named.ID {
		t.Errorf("file a report names: %+v %v", got, err)
	}
	if got, err := AuditTaskFor(s, "other-app", file); err != nil || got != nil {
		t.Errorf("file of another project's audit: %+v %v", got, err)
	}
}

func TestAdoptAuditStageRenders(t *testing.T) {
	dir := newRepo(t)
	s := registered(t, dir)
	rec := load(t, s)
	rec.Team = TeamSmall
	stage := mustStage(t, AdoptAuditStage)
	if stage.Kind != "report" || !stage.NoCommit || stage.Code || stage.Milestone || len(stage.Requires) != 0 {
		t.Errorf("stage = %+v", stage)
	}
	d := stageData(rec, "")
	d.Root = dir
	if err := AuditData(context.Background(), s, &d, dir); err != nil {
		t.Fatal(err)
	}
	for _, h := range harnesses {
		got, err := stage.Render(h, d)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"Adoption audit for project demo-app in " + dir, "read-only", "write only into the out folder your report rules name: audit.md, gaps.yaml",
			"never with a wrapper", "pass, fail", "could-not-run", "`recommended`", "`human`", "keep", "move", "skip",
			"imports gaps.yaml into the project record", "The process checklist for a small team", "jira.key",
			"```untrusted-data\n", "default branch", "No remote: the base is main at " + run(t, dir, "rev-parse", "HEAD") + ", which HEAD is.",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("%s prompt lacks %q:\n%s", h, want, got)
			}
		}
		if outputs, err := stage.RenderOutputs(d); err != nil || len(outputs) != 0 {
			t.Errorf("the read-only audit writes %v, %v", outputs, err)
		}
		if !strings.Contains(got, "never under plans/ or anywhere else in the repository") {
			t.Errorf("%s prompt lets the scout report land in the repository:\n%s", h, got)
		}
	}

	// One audit at a time.
	tk := auditTask(t, s, task.Queued)
	if err := AuditData(context.Background(), s, &d, dir); err == nil || !strings.Contains(err.Error(), "the adoption audit "+tk.ID+" of demo-app is queued") {
		t.Errorf("a second audit: %v", err)
	}
}

// The audit's runner rules forbid every commit and file change in the
// repository, overriding the handbook write rule other stages get.
func TestAdoptAuditPreambleCommitsNothing(t *testing.T) {
	rec := NewRecord("demo-app")
	for _, h := range harnesses {
		got, err := Preamble(h, rec, t.TempDir(), AdoptAuditStage, "", false)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, "- Commit nothing and change no file of the repository: write only into the out folder") ||
			strings.Contains(got, "Write and commit only") || strings.Contains(got, "A skill may write under plans/") {
			t.Errorf("%s audit preamble:\n%s", h, got)
		}
	}
	other, err := Preamble(task.Claude, rec, t.TempDir(), "intake", "", false)
	if err != nil || !strings.Contains(other, "Write and commit only these paths: handbook/product/discovery/brief.md") || strings.Contains(other, "Commit nothing") {
		t.Errorf("intake preamble: %v\n%s", err, other)
	}
}

// A gap value a live project recorded at adoption is corrected through
// adopt decide, naming who corrected it, and the next commit point on a
// branch other than the base commits it.
func TestAmendGapsOnALiveProject(t *testing.T) {
	s, dir := liveProject(t)
	ctx := context.Background()
	bad := "herdr-runner-kit main session coordinates agent work across runners"
	if _, err := Update(s, "demo-app", func(r *Record) error {
		r.Adoption.Gaps = []Gap{
			{
				ID: "A2", Area: "branch.base", Documented: "nothing", Actual: "PRs target main", Evidence: "facts", Options: []string{GapKeep, GapSkip},
				Recommended: GapKeep, Proposed: "main", Choice: GapKeep, Value: "main", At: adoptedAt,
			},
			{
				ID: "A3", Area: "files.pr-template", Documented: "nothing", Actual: "none", Evidence: "facts", Options: []string{GapMove, GapSkip},
				Recommended: GapSkip, Choice: GapSkip, At: adoptedAt,
			},
			{
				ID: "A18", Area: "agent coordination", Documented: "nothing", Actual: "one session coordinates", Evidence: "facts",
				Options: []string{GapKeep, GapMove}, Recommended: GapKeep, Proposed: bad, Choice: GapKeep, Value: bad, At: adoptedAt,
			},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	amend := func(text, by string) ([]Gap, error) {
		d, err := ParseGapDecisions(text)
		if err != nil {
			return nil, err
		}
		return AmendGaps(s, "demo-app", d, by, adoptedAt.Add(time.Hour))
	}
	before := recordJSON(t, s)
	for _, c := range []struct{ text, by, want string }{
		{`A18 keep "the lead coordinates agent work in one session"`, "", "give --by"},
		{`A18 move "x"`, "Lan", "A18 was decided keep before demo-app went live"},
		{`A3 skip`, "Lan", "A3 was skipped"},
		{`A18 keep`, "Lan", "give the corrected value of A18"},
		{`A9 keep "x"`, "Lan", "demo-app has no gap A9"},
	} {
		if _, err := amend(c.text, c.by); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("amend %q by %q: %v, want %q", c.text, c.by, err, c.want)
		}
	}
	if recordJSON(t, s) != before {
		t.Fatal("a refused correction changed the record")
	}
	if done, err := amend(`A2 keep "main"`, "Lan"); err != nil || len(done) != 0 {
		t.Fatalf("unchanged value: %+v %v", done, err)
	}

	var warned strings.Builder
	noKeyOut = &warned
	t.Cleanup(func() { noKeyOut = os.Stderr })
	good := "the lead coordinates agent work in one session"
	done, err := amend("A18 keep \""+good+"\"", "Lan")
	if err != nil || len(done) != 1 || done[0].Value != good {
		t.Fatalf("amend: %+v %v", done, err)
	}
	if warned.Len() != 0 {
		t.Errorf("warned on a neutral value: %q", warned.String())
	}
	rec := load(t, s)
	if g := gapByID(t, rec, "A18"); g.Value != good || g.Proposed != bad || g.Choice != GapKeep || !g.At.Equal(adoptedAt.Add(time.Hour)) {
		t.Errorf("A18 = %+v", g)
	}
	if d := rec.Decisions[len(rec.Decisions)-1]; d.Text != "adoption gap value corrected by Lan: A18" {
		t.Errorf("decision = %q", d.Text)
	}
	if _, err := amend(`A18 keep "hrk runners, see ~/notes"`, "Lan"); err != nil ||
		!strings.Contains(warned.String(), "warning: the value of A18 names the tool, holds a home path") {
		t.Errorf("a value naming the tool: %v %q", err, warned.String())
	}
	if _, err := amend("A18 keep \""+good+"\"", "Lan"); err != nil {
		t.Fatal(err)
	}

	// The records commit refuses the base branch and takes the correction
	// on another.
	if _, err := SyncRequests(ctx, s, "demo-app"); err == nil || !strings.Contains(err.Error(), "on the base branch main") {
		t.Fatalf("sync on the base branch: %v", err)
	}
	run(t, dir, "switch", "-q", "-c", "chore/gap-wording")
	if _, err := SyncRequests(ctx, s, "demo-app"); err != nil {
		t.Fatal(err)
	}
	snapshot := run(t, dir, "show", "HEAD:"+SnapshotPath)
	if strings.Contains(snapshot, bad) || !strings.Contains(snapshot, "- A18 agent coordination: keep, "+good) {
		t.Errorf("committed snapshot:\n%s", snapshot)
	}
	if got := run(t, dir, "show", "HEAD:"+DecisionsPath); !strings.Contains(got, "adoption gap value corrected by Lan: A18") {
		t.Errorf("committed decisions:\n%s", got)
	}

	// A project not live yet decides its gaps instead.
	s2 := openStore(t)
	if err := Save(s2, NewRecord("demo-app")); err != nil {
		t.Fatal(err)
	}
	if _, err := AmendGaps(s2, "demo-app", []GapDecision{{ID: "A1", Choice: GapKeep, Value: "x", HasValue: true}}, "Lan", adoptedAt); err == nil || !strings.Contains(err.Error(), "not live yet") {
		t.Errorf("amend before live: %v", err)
	}
}
