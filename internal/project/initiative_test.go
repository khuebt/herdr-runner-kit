package project

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

var initiativeAt = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

const twoPhases = `phases:
  - id: P1
    ticket: GCD-41
    title: Shadow pipeline, no replies to customers
    dependsOn: []
    branch: GCD-41-ai-shadow-pipeline
    paths: [apps/server/src/modules/ai-agent/**]
    migration: true
    flag: ai_agent_shadow
  - id: P2
    ticket: GCD-42
    title: Replies behind the flag
    dependsOn: [P1]
    branch: GCD-42-ai-replies
`

// deltaPackText is a delta pack of initiative ai-agent from GCD-19 at
// version n with the phases block given. A yaml block in an earlier
// section is not the phases block.
func deltaPackText(n int, phases string) string {
	return "---\ninitiative: ai-agent\nepic: GCD-19\nversion: " + strconv.Itoa(n) + "\nbuilt-on: c920f4b0d2a0\n---\n" +
		"## Summary\nAI replies in the inbox.\n\n## Rollout\n```yaml\nflag: ai_agent_shadow\n```\n\n" +
		"## Phases\n```yaml\n" + phases + "```\n\n## Risks and dependencies\nNone.\n"
}

// commitDeltaPack commits version n of the ai-agent pack.
func commitDeltaPack(t *testing.T, dir string, n int, phases string) {
	t.Helper()
	layout, err := CommittedLayout(t.Context(), dir, "ai-agent")
	if err != nil {
		t.Fatal(err)
	}
	rel := layout.File(n)
	writeFile(t, dir, rel, deltaPackText(n, phases))
	run(t, dir, "add", rel)
	run(t, dir, "commit", "-q", "-m", "docs(initiative): ai-agent pack v"+strconv.Itoa(n))
}

// initiativeProject is requestProject with request GCD-19 ready on route
// initiative:ai-agent, on branch GCD-19-ai-agent.
func initiativeProject(t *testing.T) (*state.Store, state.Project, string) {
	t.Helper()
	s, p, dir := requestProject(t)
	if _, err := openRequest(s, p, "GCD-19", func(o *RequestOptions) { o.Title = "AI agent" }); err != nil {
		t.Fatal(err)
	}
	requestRunner(t, s, "GCD-19", "class -> large", "route -> initiative:ai-agent")
	if _, err := SetRequest(s, "demo-app", RequestMove{Key: "GCD-19", Status: RequestReady, By: "Lan Pham", Now: requestAt}); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "switch", "-q", "-c", "GCD-19-ai-agent")
	return s, p, dir
}

func openInitiative(s *state.Store, p state.Project, key, slug string) (InitiativeOpened, error) {
	return OpenInitiative(context.Background(), s, p, InitiativePackOptions{Key: key, Slug: slug, Now: initiativeAt})
}

func decideInitiative(s *state.Store, outcome string, mutate ...func(*InitiativeDecideOptions)) (InitiativeDecided, error) {
	o := InitiativeDecideOptions{Slug: "ai-agent", Outcome: outcome, By: "Sun Tran", Now: initiativeAt}
	for _, m := range mutate {
		m(&o)
	}
	return DecideInitiative(context.Background(), s, "demo-app", o)
}

func initiativeGate(t *testing.T, s *state.Store, dir string) InitiativeGate {
	t.Helper()
	rec := load(t, s)
	gates := InitiativeGates(context.Background(), dir, rec)
	if len(gates) != 1 || gates[0].Err != "" {
		t.Fatalf("gates = %+v", gates)
	}
	return gates[0]
}

func TestParseDeltaPack(t *testing.T) {
	values := map[string]string{"jira.key": "GCD"}
	pack, err := ParseDeltaPack([]byte(deltaPackText(2, twoPhases)), "ai-agent", "GCD-19", 2, values, "main")
	if err != nil {
		t.Fatal(err)
	}
	if pack.BuiltOn != "c920f4b0d2a0" || len(pack.Phases) != 2 {
		t.Fatalf("pack = %+v", pack)
	}
	p1 := pack.Phases[0]
	if p1.ID != "P1" || p1.Ticket != "GCD-41" || !p1.Migration || p1.Flag != "ai_agent_shadow" ||
		!slices.Equal(p1.Paths, []string{"apps/server/src/modules/ai-agent/**"}) || pack.Phases[1].DependsOn[0] != "P1" {
		t.Errorf("phases = %+v", pack.Phases)
	}
	withAgent := strings.Replace(deltaPackText(2, twoPhases), "    dependsOn: [P1]\n", "    dependsOn: [P1]\n    agent: claude:claude-opus-5-5:high\n", 1)
	if got, err := ParseDeltaPack([]byte(withAgent), "ai-agent", "GCD-19", 2, values, "main"); err != nil || got.Phases[1].Agent != "claude:claude-opus-5-5:high" || got.Phases[0].Agent != "" {
		t.Errorf("phase agent: %v %+v", err, got.Phases)
	}
	// A heading with a dash and a note still opens the phases section.
	withNote := strings.Replace(deltaPackText(2, twoPhases), "## Phases\n", "## Phases — one ticket each\n", 1)
	if _, err := ParseDeltaPack([]byte(withNote), "ai-agent", "GCD-19", 2, values, "main"); err != nil {
		t.Errorf("phases heading with a note: %v", err)
	}

	phase := func(fields string) string {
		return "phases:\n  - id: P1\n    ticket: GCD-41\n    title: One\n    branch: GCD-41-one\n" + fields
	}
	for _, c := range []struct{ name, text, want string }{
		{"no phases section", strings.Replace(deltaPackText(2, twoPhases), "## Phases", "## Plan", 1), `no "## Phases" section`},
		{"empty block", deltaPackText(2, ""), "the yaml block is empty"},
		{"no phase", deltaPackText(2, "phases: []\n"), "lists no phase"},
		{"unknown field", deltaPackText(2, phase("    review: required\n")), "field review not found"},
		{"duplicate id", deltaPackText(2, phase("  - id: P1\n    ticket: GCD-42\n    title: Two\n    branch: GCD-42-two\n")), `"P1" is used twice`},
		{"empty id", deltaPackText(2, "phases:\n  - ticket: GCD-41\n    title: One\n    branch: b\n"), ".id is empty"},
		{"ticket of another project", deltaPackText(2, strings.Replace(phase(""), "GCD-41", "CSD-41", 1)), "P1 ticket: request key CSD-41 does not match"},
		{"ticket with a leading zero", deltaPackText(2, strings.Replace(phase(""), "GCD-41", "GCD-041", 1)), "no leading zero"},
		{"no ticket", deltaPackText(2, strings.Replace(phase(""), "    ticket: GCD-41\n", "", 1)), "P1 ticket"},
		{"no title", deltaPackText(2, strings.Replace(phase(""), "    title: One\n", "", 1)), "P1 has no title"},
		{"no branch", deltaPackText(2, strings.Replace(phase(""), "    branch: GCD-41-one\n", "", 1)), "P1 has no branch"},
		{"remote branch", deltaPackText(2, strings.Replace(phase(""), "GCD-41-one", "origin/GCD-41-one", 1)), "without a remote"},
		{"bad branch", deltaPackText(2, strings.Replace(phase(""), "GCD-41-one", "GCD-41..one", 1)), "want one branch name"},
		{"branch twice", deltaPackText(2, phase("  - id: P2\n    ticket: GCD-42\n    title: Two\n    branch: GCD-41-one\n")), "P1 and P2 both use branch GCD-41-one"},
		{"base branch", deltaPackText(2, strings.Replace(phase(""), "GCD-41-one", "main", 1)), "P1 uses branch main, the base branch"},
		{"ticket twice", deltaPackText(2, phase("  - id: P2\n    ticket: GCD-41\n    title: Two\n    branch: GCD-42-two\n")), "P1 and P2 both take ticket GCD-41"},
		{"epic as ticket", deltaPackText(2, strings.Replace(phase(""), "ticket: GCD-41", "ticket: GCD-19", 1)), "P1 takes ticket GCD-19, the initiative's epic"},
		{"dependency twice", deltaPackText(2, phase("  - id: P2\n    ticket: GCD-42\n    title: Two\n    branch: GCD-42-two\n    dependsOn: [P1, P1]\n")), "P2 lists dependency P1 twice"},
		{"unknown agent", deltaPackText(2, phase("    agent: nosuch:model\n")), "phases: P1 agent:"},
		{"absolute path", deltaPackText(2, phase("    paths: [/etc/passwd]\n")), `phases: P1 paths glob "/etc/passwd": want a clean path`},
		{"parent path", deltaPackText(2, phase("    paths: [../x]\n")), `phases: P1 paths glob "../x": want a clean path`},
		{"path twice", deltaPackText(2, phase("    paths: [src/**, src/**]\n")), `glob "src/**" is given twice`},
		{"path with a comma", deltaPackText(2, phase("    paths: [\"a,b\"]\n")), "holds a comma"},
		{"unknown dependency", deltaPackText(2, phase("    dependsOn: [P9]\n")), `P1.dependsOn names "P9"`},
		{"cycle", deltaPackText(2, phase("    dependsOn: [P2]\n  - id: P2\n    ticket: GCD-42\n    title: Two\n    branch: GCD-42-two\n    dependsOn: [P1]\n")), "dependency cycle P1 -> P2 -> P1"},
		{"other initiative", strings.Replace(deltaPackText(2, twoPhases), "initiative: ai-agent", "initiative: inbox", 1), `names initiative "inbox", not ai-agent`},
		{"other epic", strings.Replace(deltaPackText(2, twoPhases), "epic: GCD-19", "epic: GCD-20", 1), `names epic "GCD-20", not GCD-19`},
		{"other version", strings.Replace(deltaPackText(2, twoPhases), "version: 2", "version: 1", 1), "names version 1, but it is in pack-v2"},
		{"no built-on", strings.Replace(deltaPackText(2, twoPhases), "built-on: c920f4b0d2a0\n", "", 1), "needs built-on"},
		{"unknown front matter", strings.Replace(deltaPackText(2, twoPhases), "version: 2\n", "version: 2\nstatus: draft\n", 1), "field status not found"},
		{"no front matter", "## Phases\n```yaml\n" + twoPhases + "```\n", "has no front matter"},
	} {
		if _, err := ParseDeltaPack([]byte(c.text), "ai-agent", "GCD-19", 2, values, "main"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestOpenInitiative(t *testing.T) {
	s, p, dir := initiativeProject(t)
	// The pack is committed on the current branch, never on the base.
	run(t, dir, "switch", "-q", "main")
	before := recordJSON(t, s)
	if _, err := openInitiative(s, p, "GCD-19", ""); err == nil || !strings.Contains(err.Error(), "on the base branch main") {
		t.Fatalf("pack on the base branch: %v", err)
	}
	if recordJSON(t, s) != before {
		t.Fatal("a refused pack changed the record")
	}
	run(t, dir, "switch", "-q", "GCD-19-ai-agent")

	opened, err := openInitiative(s, p, "GCD-19", "")
	if err != nil {
		t.Fatal(err)
	}
	if !opened.New || opened.Version != 1 || opened.Initiative.Slug != "ai-agent" || opened.Initiative.Epic != "GCD-19" || opened.Initiative.Title != "AI agent" {
		t.Fatalf("opened = %+v", opened)
	}
	rec := load(t, s)
	if len(rec.Initiatives) != 1 || rec.Initiatives[0].Opened != initiativeAt || rec.Decisions[len(rec.Decisions)-1].Text != "initiative ai-agent opened for request GCD-19" {
		t.Fatalf("record = %+v", rec.Initiatives)
	}
	if err := SetInitiativeTask(s, "demo-app", "ai-agent", "t9"); err != nil {
		t.Fatal(err)
	}
	commitDeltaPack(t, dir, 1, twoPhases)
	// A second pack is the next version of the same initiative.
	if opened, err = openInitiative(s, p, "GCD-19", "ai-agent"); err != nil || opened.New || opened.Version != 2 || opened.Initiative.LastTask() != "t9" {
		t.Fatalf("second pack: %+v %v", opened, err)
	}
	if err := DropInitiative(s, "demo-app", opened); err != nil {
		t.Errorf("dropping an initiative that was there already is a no-op: %v", err)
	}
	if len(load(t, s).Initiatives) != 1 {
		t.Fatal("the initiative was dropped")
	}

	for _, key := range []string{"GCD-20", "GCD-21", "GCD-22"} {
		if _, err := openRequest(s, p, key); err != nil {
			t.Fatal(err)
		}
	}
	requestRunner(t, s, "GCD-21", "class -> small", "route -> fix")
	requestRunner(t, s, "GCD-22", "class -> large", "route -> initiative:ai-agent")
	for _, key := range []string{"GCD-21", "GCD-22"} {
		if _, err := SetRequest(s, "demo-app", RequestMove{Key: key, Status: RequestReady, By: "Lan Pham", Now: requestAt}); err != nil {
			t.Fatal(err)
		}
	}
	before = recordJSON(t, s)
	for _, c := range []struct{ name, key, slug, want string }{
		{"unknown request", "GCD-99", "", "has no request GCD-99"},
		{"request in intake", "GCD-20", "", "GCD-20 is intake"},
		{"route fix", "GCD-21", "", "takes route fix, not an initiative"},
		{"slug other than the route's", "GCD-19", "inbox", "--slug inbox: request GCD-19 takes route initiative:ai-agent"},
		{"slug of another request", "GCD-22", "", "initiative ai-agent belongs to request GCD-19, not GCD-22"},
	} {
		if _, err := openInitiative(s, p, c.key, c.slug); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	if recordJSON(t, s) != before {
		t.Fatal("a refused pack changed the record")
	}
}

func TestDropInitiativeTakesBackANewOne(t *testing.T) {
	s, p, _ := initiativeProject(t)
	opened, err := openInitiative(s, p, "GCD-19", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := DropInitiative(s, "demo-app", opened); err != nil {
		t.Fatal(err)
	}
	rec := load(t, s)
	if len(rec.Initiatives) != 0 || strings.HasPrefix(rec.Decisions[len(rec.Decisions)-1].Text, "initiative ai-agent") {
		t.Fatalf("record after the drop: %+v %+v", rec.Initiatives, rec.Decisions)
	}
}

func TestInitiativeGate(t *testing.T) {
	s, p, dir := initiativeProject(t)
	if _, err := openInitiative(s, p, "GCD-19", ""); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := decideInitiative(s, "approve"); err == nil || !strings.Contains(err.Error(), "HEAD holds no pack under "+InitiativeDir("ai-agent")+"/; write it first: hrk project initiative pack GCD-19") {
		t.Fatalf("approve without a pack: %v", err)
	}
	commitDeltaPack(t, dir, 1, twoPhases)
	g := initiativeGate(t, s, dir)
	if g.Status() != GateOpen || !g.Waiting() || g.Passed() {
		t.Fatalf("a pack with no outcome: %s %v %v", g.Status(), g.Waiting(), g.Passed())
	}
	if err := RequireInitiative(ctx, dir, load(t, s), "ai-agent"); err == nil || !strings.Contains(err.Error(), "the gate of initiative ai-agent is open") {
		t.Errorf("phases before an approval: %v", err)
	}

	// The user owns the gate: a name is required, and a rejection's reason.
	if _, err := decideInitiative(s, "approve", func(o *InitiativeDecideOptions) { o.By = " " }); err == nil || !strings.Contains(err.Error(), "--by") {
		t.Errorf("approve without --by: %v", err)
	}
	if _, err := decideInitiative(s, "reject"); err == nil || !strings.Contains(err.Error(), "--note") {
		t.Errorf("reject without --note: %v", err)
	}
	writeFile(t, dir, InitiativePackDir("ai-agent", 1)+"/"+DeltaPackFile, "edited\n")
	if _, err := decideInitiative(s, "approve"); err == nil || !strings.Contains(err.Error(), "has changes not committed") {
		t.Errorf("approve a pack with changes not committed: %v", err)
	}
	run(t, dir, "checkout", "--", ".")
	run(t, dir, "switch", "-q", "--detach", "HEAD")
	if _, err := decideInitiative(s, "approve"); err == nil || !strings.Contains(err.Error(), "detached HEAD") {
		t.Errorf("approve on a detached HEAD: %v", err)
	}
	run(t, dir, "switch", "-q", "GCD-19-ai-agent")

	commits := commitCount(t, dir)
	d, err := decideInitiative(s, "approve")
	if err != nil {
		t.Fatal(err)
	}
	if d.Version != "v1" || d.Phases != 2 || d.Commit == "" || d.Replaced != "" || commitCount(t, dir) != commits+1 {
		t.Fatalf("approve: %+v", d)
	}
	// GCD-19-ai-agent does not match feat/ABC-<n>-<slug>, so the epic gives the key.
	if msg := run(t, dir, "log", "-1", "--format=%s"); msg != "GCD-19 docs(project): approve initiative ai-agent pack v1" {
		t.Errorf("commit message %q", msg)
	}
	tree := run(t, dir, "rev-parse", "HEAD:"+InitiativePackDir("ai-agent", 1))
	in := load(t, s).Initiatives[0]
	if in.Gate.Status != GateApproved || in.Gate.Version != "v1" || in.Gate.By != "Sun Tran" || in.Gate.Content != tree {
		t.Fatalf("gate = %+v, want content %s", in.Gate, tree)
	}
	if snap := run(t, dir, "show", "HEAD:"+SnapshotPath); !strings.Contains(snap, "- Initiative ai-agent (GCD-19): approved v1 by Sun Tran on 2026-12-11") ||
		!strings.Contains(snap, "initiatives:\n  - slug: ai-agent\n") || strings.Contains(snap, "tasks:") {
		t.Errorf("snapshot:\n%s", snap)
	}
	if err := RequireInitiative(ctx, dir, load(t, s), "ai-agent"); err != nil {
		t.Errorf("phases after the approval: %v", err)
	}
	if _, err := decideInitiative(s, "approve"); err == nil || !strings.Contains(err.Error(), "initiative ai-agent pack v1 already has an outcome") {
		t.Errorf("approve twice: %v", err)
	}

	// A changed pack under the same version reopens the gate.
	commitDeltaPack(t, dir, 1, strings.Replace(twoPhases, "Replies behind the flag", "Replies to every customer", 1))
	g = initiativeGate(t, s, dir)
	if g.Status() != GateChanged || !g.Waiting() || g.Passed() {
		t.Fatalf("a changed pack: %s %v %v", g.Status(), g.Waiting(), g.Passed())
	}
	if err := RequireInitiative(ctx, dir, load(t, s), "ai-agent"); err == nil || !strings.Contains(err.Error(), "changed since its approval") {
		t.Errorf("phases after the pack changed: %v", err)
	}
	if d, err = decideInitiative(s, "approve"); err != nil || d.Replaced != GateApproved {
		t.Fatalf("approve the changed pack: %+v %v", d, err)
	}
	if g = initiativeGate(t, s, dir); !g.Passed() {
		t.Fatal("the changed pack approved does not pass")
	}

	// A request of class scope for the initiative reopens its gate, until a
	// new pack is approved.
	if _, err := openRequest(s, p, "GCD-31", func(o *RequestOptions) { o.Class, o.Initiative = ClassScope, "ai-agent" }); err != nil {
		t.Fatal(err)
	}
	if _, err := openRequest(s, p, "GCD-3", func(o *RequestOptions) { o.Class, o.Initiative = ClassScope, "ai-agent" }); err != nil {
		t.Fatal(err)
	}
	in = load(t, s).Initiatives[0]
	if !in.Reapproval.Needed || in.Reapproval.Reason != "scope changed by GCD-31, GCD-3" {
		t.Fatalf("reapproval = %+v", in.Reapproval)
	}
	g = initiativeGate(t, s, dir)
	if g.Status() != GateReopened || g.Passed() || g.Waiting() {
		t.Fatalf("a reopened gate: %s %v %v", g.Status(), g.Passed(), g.Waiting())
	}
	if err := RequireInitiative(ctx, dir, load(t, s), "ai-agent"); err == nil || !strings.Contains(err.Error(), "needs its pack approved again: scope changed by GCD-31, GCD-3") {
		t.Errorf("phases while the gate is reopened: %v", err)
	}
	if _, err := decideInitiative(s, "approve"); err == nil || !strings.Contains(err.Error(), "already has an outcome") {
		t.Errorf("approve the same pack again: %v", err)
	}
	commitDeltaPack(t, dir, 2, twoPhases)
	if d, err = decideInitiative(s, "approve"); err != nil || d.Version != "v2" || !d.Reapproved {
		t.Fatalf("approve pack v2: %+v %v", d, err)
	}
	if in = load(t, s).Initiatives[0]; in.Reapproval.Needed {
		t.Fatalf("the approval left the reapproval: %+v", in.Reapproval)
	}
	if got := load(t, s).Decisions; !strings.Contains(got[len(got)-1].Text, "initiative ai-agent pack v2 approved by Sun Tran; this approves the scope change of scope changed by GCD-31, GCD-3") {
		t.Errorf("decision = %q", got[len(got)-1].Text)
	}
}

func TestInitiativeApprovalChecksThePhases(t *testing.T) {
	s, p, dir := initiativeProject(t)
	if _, err := openInitiative(s, p, "GCD-19", ""); err != nil {
		t.Fatal(err)
	}
	commitDeltaPack(t, dir, 1, strings.Replace(twoPhases, "dependsOn: []", "dependsOn: [P2]", 1))
	before := recordJSON(t, s)
	if _, err := decideInitiative(s, "approve"); err == nil || !strings.Contains(err.Error(), "dependency cycle P1 -> P2 -> P1") ||
		!strings.Contains(err.Error(), "as a new version") {
		t.Fatalf("approve a pack with a cycle: %v", err)
	}
	if recordJSON(t, s) != before {
		t.Fatal("a refused approval changed the record")
	}
	// Changes and a rejection need no valid phases.
	d, err := decideInitiative(s, "changes")
	if err != nil || d.Status != GateChangesRequested {
		t.Fatalf("changes: %+v %v", d, err)
	}
	commitDeltaPack(t, dir, 2, twoPhases)
	if d, err = decideInitiative(s, "reject", func(o *InitiativeDecideOptions) { o.Note = "out of budget, token=abc123secretvalue" }); err != nil || d.Status != GateRejected {
		t.Fatalf("reject: %+v %v", d, err)
	}
	in := load(t, s).Initiatives[0]
	if strings.Contains(in.Gate.Note, "abc123secretvalue") {
		t.Errorf("the note keeps a secret: %q", in.Gate.Note)
	}
	if g := initiativeGate(t, s, dir); g.Status() != GateRejected || g.Waiting() {
		t.Errorf("rejected gate: %s %v", g.Status(), g.Waiting())
	}
}

func TestScopeRequestNeedsAnApprovedInitiative(t *testing.T) {
	s, p, dir := initiativeProject(t)
	for _, c := range []struct{ name, initiative, want string }{
		{"no initiative", "", "changes the scope of an initiative: name it with --initiative"},
		{"unknown initiative", "inbox", "has no initiative inbox"},
	} {
		if _, err := openRequest(s, p, "GCD-31", func(o *RequestOptions) { o.Class, o.Initiative = ClassScope, c.initiative }); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	if _, err := openInitiative(s, p, "GCD-19", ""); err != nil {
		t.Fatal(err)
	}
	commitDeltaPack(t, dir, 1, twoPhases)
	before := recordJSON(t, s)
	if _, err := openRequest(s, p, "GCD-31", func(o *RequestOptions) { o.Class, o.Initiative = ClassScope, "ai-agent" }); err == nil || !strings.Contains(err.Error(), "has no approved pack to reopen") {
		t.Errorf("scope of a pack not approved yet: %v", err)
	}
	if recordJSON(t, s) != before {
		t.Fatal("a refused scope request changed the record")
	}

	// A request made ready as a scope change reopens the gate then, once.
	if _, err := decideInitiative(s, "approve"); err != nil {
		t.Fatal(err)
	}
	if _, err := openRequest(s, p, "GCD-32", func(o *RequestOptions) { o.Initiative = "ai-agent" }); err != nil {
		t.Fatal(err)
	}
	requestRunner(t, s, "GCD-32", "class -> scope", "route -> initiative:inbox")
	set := func(route string) error {
		_, err := SetRequest(s, "demo-app", RequestMove{Key: "GCD-32", Status: RequestReady, Route: route, By: "Lan Pham", Now: requestAt})
		return err
	}
	if err := set(""); err == nil || !strings.Contains(err.Error(), "takes its route: --route initiative:ai-agent") {
		t.Errorf("scope on another initiative's route: %v", err)
	}
	if err := set("initiative:ai-agent"); err != nil {
		t.Fatal(err)
	}
	if in := load(t, s).Initiatives[0]; in.Reapproval.Reason != "scope changed by GCD-32" {
		t.Fatalf("reapproval = %+v", in.Reapproval)
	}
	// The delta pack's runner carries GCD-19, so that request is started.
	packer := &task.Task{
		Kind: "report", Agent: "claude", Title: "pack", Owner: task.ProjectOwner("demo-app"), Project: "demo-app",
		Stage: DeltaPackStage, Ticket: "GCD-19", Gate: task.GateAuto, Status: task.Done,
	}
	if err := s.Create(packer); err != nil {
		t.Fatal(err)
	}
	tasks, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	rec := load(t, s)
	r := Status(&rec, p, tasks, initiativeAt)
	r.Initiatives = InitiativeGates(context.Background(), dir, rec)
	if next := r.Next(); !strings.Contains(next, "request GCD-32 changes the approved scope of initiative ai-agent") ||
		!strings.Contains(next, "hrk project initiative pack GCD-19 --project demo-app --stdin") {
		t.Errorf("next = %s", next)
	}
	commitDeltaPack(t, dir, 2, twoPhases)
	if _, err := decideInitiative(s, "approve"); err != nil {
		t.Fatal(err)
	}
	rec = load(t, s)
	if r = Status(&rec, p, tasks, initiativeAt); r.Ready != nil {
		t.Errorf("a scope request taken in by an approved pack still waits: %+v", r.Ready)
	}
}

func TestInitiativeStatusAndNext(t *testing.T) {
	s, p, dir := initiativeProject(t)
	rec := load(t, s)
	r := Status(&rec, p, nil, initiativeAt)
	if next := r.Next(); !strings.Contains(next, "request GCD-19 is ready for initiative ai-agent: start its delta pack: hrk project initiative pack GCD-19 --project demo-app") {
		t.Errorf("next for a ready large request = %s", next)
	}
	if _, err := openInitiative(s, p, "GCD-19", ""); err != nil {
		t.Fatal(err)
	}
	commitDeltaPack(t, dir, 1, twoPhases)
	rec = load(t, s)
	r = Status(&rec, p, nil, initiativeAt)
	r.Initiatives = InitiativeGates(context.Background(), dir, rec)
	if next := r.Next(); !strings.Contains(next, "the delta pack of initiative ai-agent is committed at "+InitiativePackDir("ai-agent", 1)+"/pack.md") ||
		!strings.Contains(next, "hrk project initiative approve|changes|reject ai-agent --by <name> --project demo-app") {
		t.Errorf("next for a pack waiting = %s", next)
	}
	if text := r.Text(); !strings.Contains(text, "initiatives: ai-agent GCD-19 open pack v1\n") {
		t.Errorf("status:\n%s", text)
	}

	st, err := ReadInitiativeStatus(context.Background(), dir, rec, "ai-agent")
	if err != nil {
		t.Fatal(err)
	}
	text := st.Text("demo-app")
	for _, want := range []string{
		"initiative ai-agent · epic GCD-19 · AI agent\n",
		"gate: open; pack v1 committed; outcome: open\n",
		"phases: 2, built on c920f4b0d2a0\n",
		"- P1 GCD-41 Shadow pipeline, no replies to customers (branch GCD-41-ai-shadow-pipeline, migration, flag ai_agent_shadow)\n",
		"- P2 GCD-42 Replies behind the flag (branch GCD-42-ai-replies, after P1)\n",
		"next: ask the user to read",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("initiative status lacks %q:\n%s", want, text)
		}
	}
	if _, err := ReadInitiativeStatus(context.Background(), dir, rec, "inbox"); err == nil || !strings.Contains(err.Error(), "has no initiative inbox") {
		t.Errorf("status of an unknown initiative: %v", err)
	}
	commitDeltaPack(t, dir, 2, "phases: []\n")
	if st, err = ReadInitiativeStatus(context.Background(), dir, rec, "ai-agent"); err != nil || !strings.Contains(st.Text("demo-app"), "phases: pack v2 does not check: phases: the block lists no phase") {
		t.Errorf("status of a pack that does not check: %v\n%s", err, st.Text("demo-app"))
	}
}

func TestDeltaPackStage(t *testing.T) {
	s, p, dir := initiativeProject(t)
	opened, err := openInitiative(s, p, "GCD-19", "")
	if err != nil {
		t.Fatal(err)
	}
	stage := mustStage(t, DeltaPackStage)
	if stage.Kind != "report" || stage.NoCommit || stage.Milestone || !stage.Keep || len(stage.Requires) != 0 {
		t.Fatalf("stage = %+v", stage)
	}
	if slices.Contains(StageNames(), DeltaPackStage) {
		t.Error("project run lists the delta-pack stage")
	}
	rec := load(t, s)
	if err := CheckRequires(context.Background(), dir, rec, stage); err != nil {
		t.Errorf("a live project runs the delta-pack stage: %v", err)
	}
	notLive := rec
	notLive.Mode, notLive.Adoption = "", nil
	if err := CheckRequires(context.Background(), dir, notLive, stage); err == nil || !strings.Contains(err.Error(), "not a live project") {
		t.Errorf("a project that is not live runs the delta-pack stage: %v", err)
	}

	data := NewStageData(rec, dir, Tools{}, "Phase the rollout by tenant", initiativeAt)
	if err := DeltaPackStageData(context.Background(), s, &data, dir, opened); err != nil {
		t.Fatal(err)
	}
	text, err := stage.Render(task.Claude, data)
	if err != nil {
		t.Fatal(err)
	}
	folder := InitiativePackDir("ai-agent", 1)
	for _, want := range []string{
		"Delta pack v1 of initiative ai-agent for live project demo-app, from request GCD-19",
		"`git -C " + dir + " branch --show-current` must name a branch other than main",
		"Write " + folder + "/pack.md",
		"git -C " + dir + " rev-parse main",
		"review.paths (migrations/**, src/auth/**)",
		"/ak:scout",
		"Commit only " + folder + "/ (\"docs(initiative): ai-agent pack v1\")",
		"````markdown\n---\ninitiative: ai-agent\nepic: GCD-19\nversion: 1\n",
		"## Compatibility with the live release",
		"## Migration order",
		"## Phases\n```yaml\nphases:\n  - id: P1",
		"## Docs affected",
		"```untrusted-data\nrequest: GCD-19\ntitle: AI agent",
		"```untrusted-data\nPhase the rollout by tenant",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("delta-pack prompt lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "version before this one") {
		t.Error("the first pack is told to read a previous one")
	}
	if err := SetInitiativeTask(s, "demo-app", "ai-agent", "t9"); err != nil {
		t.Fatal(err)
	}
	commitDeltaPack(t, dir, 1, twoPhases)
	if opened, err = openInitiative(s, p, "GCD-19", ""); err != nil {
		t.Fatal(err)
	}
	if err := DeltaPackStageData(context.Background(), s, &data, dir, opened); err != nil {
		t.Fatal(err)
	}
	if text, err = stage.Render(task.Claude, data); err != nil || !strings.Contains(text, "Read "+folder+"/pack.md, the version before this one") {
		t.Errorf("second pack prompt: %v\n%s", err, text)
	}

	rec = load(t, s)
	pre, err := Preamble(task.Claude, rec, dir, DeltaPackStage, "GCD-19", false)
	if err != nil {
		t.Fatal(err)
	}
	// The kept runner writes each revision the user asks for as the next
	// pack-v<n> folder, so its write rule covers the whole initiative folder.
	if !strings.Contains(pre, "Write and commit only these paths: "+InitiativeDir("ai-agent")+"/.") || !strings.Contains(pre, "carries the ticket GCD-19") {
		t.Errorf("delta-pack preamble:\n%s", pre)
	}
	if !strings.Contains(text, "never edit a pack folder that is already committed") ||
		!strings.Contains(text, "write the next version in a new pack-v<n> folder under "+InitiativeDir("ai-agent")+"/") {
		t.Errorf("delta-pack prompt lacks the revision rule:\n%s", text)
	}
	// With no initiative for its ticket, the runner may write only under
	// the initiatives folder.
	if pre, err = Preamble(task.Claude, rec, dir, DeltaPackStage, "GCD-77", false); err != nil || !strings.Contains(pre, "Write and commit only these paths: "+InitiativesDir+"/.") {
		t.Errorf("delta-pack preamble without an initiative: %v\n%s", err, pre)
	}
}

func TestInitiativesRefusedOnAProjectThatIsNotLive(t *testing.T) {
	dir := newRepo(t)
	s := registered(t, dir)
	p, err := s.ProjectByName("demo-app")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openInitiative(s, p, "GCD-19", ""); err == nil || !strings.Contains(err.Error(), "not a live project") {
		t.Errorf("pack: %v", err)
	}
	if _, err := decideInitiative(s, "approve"); err == nil || !strings.Contains(err.Error(), "not a live project") {
		t.Errorf("approve: %v", err)
	}
}

func TestRecordValidatesInitiatives(t *testing.T) {
	good := Initiative{Slug: "ai-agent", Epic: "GCD-19", Gate: Gate{Status: GateApproved, Version: "v1"}}
	for _, c := range []struct {
		name string
		list []Initiative
		want string
	}{
		{"bad slug", []Initiative{{Slug: "AI Agent", Epic: "GCD-19"}}, `initiative "AI Agent"`},
		{"slug twice", []Initiative{good, {Slug: "ai-agent", Epic: "GCD-20"}}, "initiative ai-agent is recorded twice"},
		{"bad epic", []Initiative{{Slug: "ai-agent", Epic: "gcd"}}, `epic "gcd"`},
		{"epic twice", []Initiative{good, {Slug: "inbox", Epic: "GCD-19"}}, "ai-agent and inbox both come from request GCD-19"},
		{"bad status", []Initiative{{Slug: "ai-agent", Epic: "GCD-19", Gate: Gate{Status: "done"}}}, `gate status "done"`},
		{"waived", []Initiative{{Slug: "ai-agent", Epic: "GCD-19", Gate: Gate{Waived: true}}}, "cannot be waived"},
	} {
		if err := checkInitiatives(c.list); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	if err := checkInitiatives([]Initiative{good, {Slug: "inbox", Epic: "GCD-30"}}); err != nil {
		t.Error(err)
	}
}

// approvedInitiative is initiativeProject with pack v1 of ai-agent
// committed and approved.
func approvedInitiative(t *testing.T, folders ...string) (*state.Store, state.Project, string) {
	t.Helper()
	s, p, dir := initiativeProject(t)
	if len(folders) > 0 && folders[0] != "" {
		if _, err := SetProcess(t.Context(), s, "demo-app", map[string]string{InitiativesKey: folders[0]}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := openInitiative(s, p, "GCD-19", ""); err != nil {
		t.Fatal(err)
	}
	commitDeltaPack(t, dir, 1, twoPhases)
	if _, err := decideInitiative(s, "approve"); err != nil {
		t.Fatal(err)
	}
	return s, p, dir
}

func TestInitiativeGateReopensWhenTheApprovedPackIsGone(t *testing.T) {
	ctx := context.Background()
	v1, v2 := InitiativePackDir("ai-agent", 1), InitiativePackDir("ai-agent", 2)
	for _, c := range []struct {
		name string
		move func(t *testing.T, dir string)
	}{
		{"renamed and edited", func(t *testing.T, dir string) {
			run(t, dir, "mv", v1, v2)
			writeFile(t, dir, v2+"/"+DeltaPackFile, deltaPackText(2, strings.Replace(twoPhases, "Replies behind the flag", "Replies to every customer", 1)))
			run(t, dir, "add", "-A")
			run(t, dir, "commit", "-q", "-m", "docs(initiative): move pack")
		}},
		{"deleted, then a new pack", func(t *testing.T, dir string) {
			run(t, dir, "rm", "-q", "-r", v1)
			run(t, dir, "commit", "-q", "-m", "docs(initiative): drop pack v1")
			commitDeltaPack(t, dir, 2, twoPhases)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _, dir := approvedInitiative(t)
			c.move(t, dir)
			g := initiativeGate(t, s, dir)
			if !g.Gate.Missing || !g.Gate.Changed || g.Gate.Committed != 2 {
				t.Fatalf("gate = %+v", g.Gate)
			}
			if g.Status() != GateOpen || g.Passed() || !g.Waiting() {
				t.Fatalf("the approved pack is gone: %s passed=%v waiting=%v", g.Status(), g.Passed(), g.Waiting())
			}
			if err := RequireInitiative(ctx, dir, load(t, s), "ai-agent"); err == nil || !strings.Contains(err.Error(), v1+", so its approval no longer holds") {
				t.Errorf("phases after the approved pack is gone: %v", err)
			}
			st, err := ReadInitiativeStatus(ctx, dir, load(t, s), "ai-agent")
			if err != nil {
				t.Fatal(err)
			}
			if text := st.Text("demo-app"); !strings.Contains(text, "warning: pack v1, which was approved, is no longer committed at "+v1+"/") ||
				!strings.Contains(text, "next: ask the user to read "+v2+"/pack.md") {
				t.Errorf("status:\n%s", text)
			}
			// The user decides the pack HEAD holds, which passes again.
			if d, err := decideInitiative(s, "approve"); err != nil || d.Version != "v2" {
				t.Fatalf("approve v2: %+v %v", d, err)
			}
			if err := RequireInitiative(ctx, dir, load(t, s), "ai-agent"); err != nil {
				t.Errorf("phases after v2 is approved: %v", err)
			}
		})
	}
	t.Run("deleted with no other pack", func(t *testing.T) {
		s, _, dir := approvedInitiative(t)
		run(t, dir, "rm", "-q", "-r", v1)
		run(t, dir, "commit", "-q", "-m", "docs(initiative): drop pack v1")
		if g := initiativeGate(t, s, dir); g.Passed() || g.Status() != GateOpen || g.Gate.Committed != 0 {
			t.Fatalf("no pack left: %s passed=%v %+v", g.Status(), g.Passed(), g.Gate)
		}
	})
}

func TestScopeRequestTakenBackClosesTheGateItReopened(t *testing.T) {
	ctx := context.Background()
	s, p, dir := approvedInitiative(t)
	scope := func(o *RequestOptions) { o.Class, o.Initiative = ClassScope, "ai-agent" }
	var opened []RequestOpened
	for _, key := range []string{"GCD-31", "GCD-32", "GCD-33"} {
		o, err := openRequest(s, p, key, scope)
		if err != nil {
			t.Fatal(err)
		}
		opened = append(opened, o)
	}
	reason := func() Reapproval { return load(t, s).Initiatives[0].Reapproval }
	if r := reason(); r.Reason != "scope changed by GCD-31, GCD-32, GCD-33" {
		t.Fatalf("reapproval = %+v", r)
	}
	move := func(key, status, route string) {
		t.Helper()
		if _, err := SetRequest(s, "demo-app", RequestMove{Key: key, Status: status, Route: route, Note: "not now", By: "Lan Pham", Now: requestAt}); err != nil {
			t.Fatal(err)
		}
	}
	move("GCD-31", RequestRejected, "")
	if r := reason(); !r.Needed || r.Reason != "scope changed by GCD-32, GCD-33" {
		t.Fatalf("after GCD-31 is rejected: %+v", r)
	}
	if got := load(t, s).Decisions; !strings.Contains(got[len(got)-1].Text, "initiative ai-agent no longer waits on it for re-approval") {
		t.Errorf("decision = %q", got[len(got)-1].Text)
	}
	// A request whose runner failed to start is dropped with its key.
	if err := DropRequest(s, p, opened[2]); err != nil {
		t.Fatal(err)
	}
	if r := reason(); !r.Needed || r.Reason != "scope changed by GCD-32" {
		t.Fatalf("after GCD-33 is dropped: %+v", r)
	}
	move("GCD-32", RequestBacklog, "")
	if r := reason(); r.Needed || r.Reason != "" {
		t.Fatalf("after GCD-32 goes to the backlog: %+v", r)
	}
	if err := RequireInitiative(ctx, dir, load(t, s), "ai-agent"); err != nil {
		t.Errorf("phases once every scope change is taken back: %v", err)
	}
	// Made ready from the backlog, it reopens the gate again.
	move("GCD-32", RequestReady, "initiative:ai-agent")
	if r := reason(); !r.Needed || r.Reason != "scope changed by GCD-32" {
		t.Fatalf("after GCD-32 is made ready: %+v", r)
	}
	// A request of another class leaves the reason as it is.
	if _, err := openRequest(s, p, "GCD-34"); err != nil {
		t.Fatal(err)
	}
	move("GCD-34", RequestRejected, "")
	if r := reason(); r.Reason != "scope changed by GCD-32" {
		t.Fatalf("after another request is rejected: %+v", r)
	}
}

func TestOpenInitiativeRefusesWhileItsRunnerWorks(t *testing.T) {
	s, p, _ := initiativeProject(t)
	if _, err := openInitiative(s, p, "GCD-19", ""); err != nil {
		t.Fatal(err)
	}
	packer := &task.Task{
		Kind: "report", Agent: "claude", Title: "pack", Owner: task.ProjectOwner("demo-app"), Project: "demo-app",
		Stage: DeltaPackStage, Ticket: "GCD-19", Gate: task.GateAuto, Status: task.Running,
	}
	if err := s.Create(packer); err != nil {
		t.Fatal(err)
	}
	if err := SetInitiativeTask(s, "demo-app", "ai-agent", packer.ID); err != nil {
		t.Fatal(err)
	}
	before := recordJSON(t, s)
	if _, err := openInitiative(s, p, "GCD-19", ""); err == nil ||
		!strings.Contains(err.Error(), "initiative ai-agent already has delta-pack runner "+packer.ID+", which is running") ||
		!strings.Contains(err.Error(), "hrk project initiative changes ai-agent --by <name> --stdin") {
		t.Fatalf("a second pack while the first runs: %v", err)
	}
	if recordJSON(t, s) != before {
		t.Fatal("a refused pack changed the record")
	}
	if _, _, err := s.SetStatus(packer.ID, task.Done); err != nil {
		t.Fatal(err)
	}
	if _, err := openInitiative(s, p, "GCD-19", ""); err != nil {
		t.Errorf("a pack once the first runner is done: %v", err)
	}
}

// A request whose work is done takes no new pack, and the refusal names a
// command that runs rather than a move the record refuses.
func TestOpenInitiativeRefusesADoneRequest(t *testing.T) {
	s, p, _ := initiativeProject(t)
	for _, status := range []string{RequestMerged, RequestReleased} {
		if _, err := Update(s, "demo-app", func(r *Record) error {
			q, err := findRequest(r, "GCD-19")
			q.Status = status
			return err
		}); err != nil {
			t.Fatal(err)
		}
		_, err := openInitiative(s, p, "GCD-19", "")
		if err == nil || !strings.Contains(err.Error(), "request GCD-19 is "+status+": its work is done") || strings.Contains(err.Error(), "request set") {
			t.Errorf("%s: %v", status, err)
		}
	}
}

func TestInitiativeFlatVersionsAndDecisions(t *testing.T) {
	s, p, dir := initiativeProject(t)
	if _, err := SetProcess(t.Context(), s, "demo-app", map[string]string{InitiativesKey: "handbook/initiatives"}); err != nil {
		t.Fatal(err)
	}
	opened, err := openInitiative(s, p, "GCD-19", "")
	if err != nil {
		t.Fatal(err)
	}
	commitDeltaPack(t, dir, 1, twoPhases)
	// Other initiatives and unrelated files do not advance this one's version.
	writeFile(t, dir, "handbook/initiatives/another-pack-v99.md", "unrelated")
	writeFile(t, dir, "handbook/initiatives/ai-agent-pack-v3.md.bak", "unrelated")
	run(t, dir, "add", "handbook/initiatives")
	run(t, dir, "commit", "-qm", "docs: unrelated packs")
	if d, err := decideInitiative(s, "changes", func(o *InitiativeDecideOptions) { o.Note = "Clarify rollout" }); err != nil || d.File != "handbook/initiatives/ai-agent-pack-v1.md" {
		t.Fatalf("changes: %+v %v", d, err)
	}
	if opened, err = openInitiative(s, p, "GCD-19", ""); err != nil || opened.Version != 2 {
		t.Fatalf("next pack: %+v %v", opened, err)
	}
	data := NewStageData(load(t, s), dir, Tools{}, "", initiativeAt)
	if err := DeltaPackStageData(t.Context(), s, &data, dir, opened); err != nil {
		t.Fatal(err)
	}
	if data.PackFile != "handbook/initiatives/ai-agent-pack-v2.md" || data.PreviousPack != "handbook/initiatives/ai-agent-pack-v1.md" {
		t.Fatalf("stage: %+v", data)
	}
	pre, err := Preamble(task.Claude, load(t, s), dir, DeltaPackStage, "GCD-19", false)
	if err != nil || !strings.Contains(pre, "handbook/initiatives/ai-agent-pack-v<n>.md") {
		t.Fatalf("preamble: %s %v", pre, err)
	}
	commitDeltaPack(t, dir, 2, twoPhases)
	if _, err := decideInitiative(s, "reject", func(o *InitiativeDecideOptions) { o.Note = "Wrong scope" }); err != nil {
		t.Fatal(err)
	}
	commitDeltaPack(t, dir, 3, twoPhases)
	if _, err := decideInitiative(s, "approve"); err != nil {
		t.Fatal(err)
	}
	// A sibling file does not invalidate the approved file's blob.
	writeFile(t, dir, "handbook/initiatives/another-pack-v99.md", "updated")
	run(t, dir, "commit", "-qam", "docs: update unrelated pack")
	if err := RequireInitiative(t.Context(), dir, load(t, s), "ai-agent"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "handbook/initiatives/ai-agent-pack-v3.md", deltaPackText(3, twoPhases)+"Changed\n")
	run(t, dir, "commit", "-qam", "docs: change approved pack")
	if g := initiativeGate(t, s, dir); !g.Gate.Changed {
		t.Fatalf("changed file gate: %+v", g)
	}
	run(t, dir, "rm", "handbook/initiatives/ai-agent-pack-v3.md")
	run(t, dir, "commit", "-qm", "docs: remove approved pack")
	if g := initiativeGate(t, s, dir); !g.Gate.Missing || !g.Gate.Changed {
		t.Fatalf("missing file gate: %+v", g)
	}
}

func TestInitiativeLayoutRejectsUnsafeRecordedPaths(t *testing.T) {
	item, ok := ProcessItemByKey(InitiativesKey)
	if !ok || handbookItem(item) {
		t.Fatal("initiative packs are optional workflow output, not a handbook scaffold document")
	}
	for _, folder := range []string{"../packs", "/packs", "packs/../other", ".git/packs", ".agents/packs", "handbook/*", "handbook/my packs", "!packs"} {
		t.Run(folder, func(t *testing.T) {
			if _, err := ParseProcessValues([]string{InitiativesKey + "=" + folder}); err == nil {
				t.Fatal("process accepted unsafe folder")
			}
			if _, err := InitiativeLayout(map[string]string{InitiativesKey: folder}, "ai-agent"); err == nil {
				t.Fatal("layout accepted hand-edited unsafe folder")
			}
		})
	}
	for _, folder := range []string{"", "handbook/initiatives", "docs/packs", "handbook/đề-xuất"} {
		if _, err := ParseProcessValues([]string{InitiativesKey + "=" + folder}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFlatPackNeverOverwritesAnUncommittedFile(t *testing.T) {
	s, p, dir := initiativeProject(t)
	if _, err := SetProcess(t.Context(), s, "demo-app", map[string]string{InitiativesKey: "docs/packs"}); err != nil {
		t.Fatal(err)
	}
	// The folder holds no pack yet, which the live-project path check accepts.
	if wrong, err := PathMismatches(t.Context(), dir, map[string]string{InitiativesKey: "docs/packs", "files.adr": "docs/adr"}, Record{}); err != nil || len(wrong) != 1 || !strings.Contains(wrong[0], "files.adr") {
		t.Fatalf("path mismatches: %v %v", wrong, err)
	}
	const notes = "hand-written notes\n"
	writeFile(t, dir, "docs/packs/ai-agent-pack-v1.md", notes)
	if _, err := openInitiative(s, p, "GCD-19", ""); err == nil || !strings.Contains(err.Error(), "docs/packs/ai-agent-pack-v1.md already exists") {
		t.Fatalf("open over an uncommitted file: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "docs/packs/ai-agent-pack-v1.md")); err != nil || string(data) != notes {
		t.Fatalf("file changed: %q %v", data, err)
	}
	if err := os.Remove(filepath.Join(dir, "docs/packs/ai-agent-pack-v1.md")); err != nil {
		t.Fatal(err)
	}
	if opened, err := openInitiative(s, p, "GCD-19", ""); err != nil || opened.Version != 1 {
		t.Fatalf("open: %+v %v", opened, err)
	}
}
