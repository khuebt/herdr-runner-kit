package project

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// statusListCap bounds the runners and waiting tasks a status lists, so the
// whole report stays about one screen.
const statusListCap = 5

// Report is a read-only view of where a project stands, built from the
// kit's record and its tasks. It never reads herdr, so it works with herdr
// down.
type Report struct {
	Name, Path string
	// Record is nil when the kit holds no record for the project.
	Record *Record
	// Remote is the URL of the repository's origin, when it has one.
	Remote string
	// PathMissing is set when the project's folder no longer exists.
	PathMissing bool
	// Reserved is set while new has not finished setting the project up,
	// or was interrupted.
	Reserved bool
	// Stage is the stage of the project's latest staged task, else intake;
	// live for a live project.
	Stage string
	// Runners are the project's tasks at work or about to start; Waiting
	// are those waiting on the user.
	Runners, Waiting []*task.Task
	// Active counts the runners that may be working now, which the
	// record's parallelWarning compares against.
	Active int
	// Latest holds the latest task of each stage. Tasks only hint at the
	// next step; gates are decided from committed artifacts.
	Latest map[string]*task.Task
	// Decide is the first open change request whose impact runner is done,
	// so it waits for the user's decision.
	Decide *Change
	// Running is the milestone in progress, if any; Nodes are the latest
	// tasks of its plan nodes, in the order they were first spawned.
	Running *Milestone
	Nodes   []*task.Task
	// PlanDone is set when the running milestone's plan runner is done.
	// The caller then reads the committed plan into Unanswered, or the
	// reason it cannot be read into PlanErr.
	PlanDone   bool
	Unanswered []string
	PlanErr    string
	// PlanWarnings are the plan's Block.Warnings, each a "warning: " line.
	PlanWarnings []string
	// Close is the latest close runner of the running milestone, and
	// CloseStale is set when the release it prepared was merged before the
	// milestone was reopened.
	Close      *task.Task
	CloseStale bool
	// Merged is the commit on the default branch that holds the release
	// notes of the running milestone, which the record still says is in
	// progress, as MergedRelease finds it; the caller reads it.
	Merged string
	// Drift lists the approved gates whose content changed since approval.
	Drift []string
	// Process is the process checklist held against the committed
	// standard, nil when it was not read; ProcessErr says why it could not
	// be read.
	Process    *ProcessCheck
	ProcessErr string
	// BaseWarning is BaseWarning for a live project: why the kit does not
	// know its base branch, "" when it does.
	BaseWarning string
	// Audit is the project's latest adoption audit when it is done and its
	// gaps were not imported since, as PendingAudit finds it.
	Audit *task.Task
	// Apply lists the process keys whose decided gap values the committed
	// standard does not hold yet, and ApplyErr why adopt apply cannot work
	// them out; Baseline is set once HEAD holds the adoption baseline. See
	// ReadAdoption.
	Apply    []string
	ApplyErr string
	Baseline bool
	// AsBuiltWarning is AsBuiltWarning for a live project.
	AsBuiltWarning string
	// AdoptionUnmerged is AdoptionUnmerged for a live project: the step
	// that brings the adoption into the base.
	AdoptionUnmerged string
	// AdoptionOrphan is AdoptionOrphan for a live project, and Moved is
	// MovedSince read at the refs as they are.
	AdoptionOrphan, Moved string
	// Drafted is the first request of a live project whose request runner
	// DraftTask is done, so its card waits for the user, and DraftReport
	// what that runner reported; Ready is the first request the user made
	// ready that no task carrying its ticket works on yet, other than its
	// own earlier runners; Started maps a request key to the latest such
	// task. Stalled is the first request in progress whose work runner
	// StalledTask ended: without done, or done while the request failed to
	// move to in-review. InReview is the first request whose work waits for
	// its merge.
	Drafted     *Request
	DraftTask   string
	DraftReport RequestReport
	Ready       *Request
	Started     map[string]string
	Stalled     *Request
	StalledTask *task.Task
	InReview    *Request
	// Initiatives are the gates of a live project's initiatives as their
	// committed packs show them; the caller reads them.
	Initiatives []InitiativeGate
	Now         time.Time
}

// Status builds the report of a registered project from its record (nil
// when there is none) and the tasks of every project.
func Status(rec *Record, reg state.Project, tasks []*task.Task, now time.Time) Report {
	r := Report{
		Name: reg.Name, Path: reg.Path, Record: rec, Reserved: reg.Reserved, Stage: "intake",
		Latest: map[string]*task.Task{}, Now: now,
	}
	for _, t := range tasks {
		if t.Project != reg.Name {
			continue
		}
		if t.Stage != "" {
			r.Stage = t.Stage // tasks come in creation order: the last one wins
			r.Latest[t.Stage] = t
		}
		if runnerActive(t.Status) {
			r.Active++
		}
		switch t.Status {
		case task.NeedsHuman, task.Held:
			r.Waiting = append(r.Waiting, t)
		case task.Queued, task.Starting, task.Running:
			r.Runners = append(r.Runners, t)
		}
	}
	if rec != nil && rec.Live() {
		r.Stage = ModeLive // a live project runs no discovery stage
		r.Drafted, r.DraftTask = draftedRequest(*rec, tasks)
		if t := taskByID(tasks, r.DraftTask); t != nil {
			r.DraftReport = ReadRequestReport(t.Decisions)
		}
		r.Started = startedRequests(reg.Name, tasks)
		if i := slices.IndexFunc(rec.Requests, func(q Request) bool {
			return q.Status == RequestReady && (r.Started[q.Key] == "" || slices.Contains(q.Tasks, r.Started[q.Key])) &&
				(q.Class != ClassScope || scopeWaiting(*rec, q))
		}); i >= 0 {
			r.Ready = &rec.Requests[i]
		}
		r.Stalled, r.StalledTask = stalledRequest(*rec, tasks)
		if i := slices.IndexFunc(rec.Requests, func(q Request) bool { return q.Status == RequestInReview }); i >= 0 {
			r.InReview = &rec.Requests[i]
		}
	}
	if rec != nil {
		done := map[string]bool{}
		for _, t := range tasks {
			if t.Project == reg.Name && t.Status == task.Done {
				done[t.ID] = true
			}
		}
		for i, c := range rec.Changes {
			if c.Status == ChangeOpen && done[c.Task] {
				r.Decide = &rec.Changes[i]
				break
			}
		}
		r.milestoneTasks(*rec, tasks)
		if !rec.Live() {
			r.Audit = PendingAudit(*rec, tasks)
		}
	}
	return r
}

// milestoneTasks fills the running milestone and the latest task of each
// of its plan nodes.
func (r *Report) milestoneTasks(rec Record, tasks []*task.Task) {
	if r.Running = RunningMilestone(rec); r.Running == nil {
		return
	}
	first := FirstStage(r.Running.ID)
	if t := r.Latest[first]; t != nil && t.Status == task.Done && r.Running.ID != ScaffoldMilestone {
		r.PlanDone = true
	}
	r.Close = r.Latest[CloseStage(r.Running.ID)]
	r.CloseStale = CloseStale(*r.Running, r.Close)
	at := map[string]int{}
	for _, t := range tasks {
		if t.Project != r.Name || t.Stage == first || !strings.HasPrefix(t.Stage, r.Running.ID+"/") {
			continue
		}
		if i, seen := at[t.Stage]; seen {
			r.Nodes[i] = t
			continue
		}
		at[t.Stage] = len(r.Nodes)
		r.Nodes = append(r.Nodes, t)
	}
}

// Text renders the report: a header, one line per fact and one
// recommended next step.
func (r Report) Text() string {
	var b strings.Builder
	rec := r.Record
	head := []string{r.Name}
	// The type and track steer discovery from a brief; a live project, or
	// one being adopted, has neither, so its header leaves them out.
	if rec != nil && !rec.Live() && !r.adopting() {
		head = append(head, rec.Type+"/"+rec.Track)
	}
	head = append(head, r.Path)
	if rec != nil && rec.Graduated != nil {
		head = append(head, "graduated "+day(rec.Graduated.At))
	}
	b.WriteString(strings.Join(head, " · ") + "\n")
	if r.Reserved {
		b.WriteString("setup: not finished\n")
	}
	if r.PathMissing {
		b.WriteString("folder: missing\n")
	}
	if r.Remote != "" {
		fmt.Fprintf(&b, "remote: %s\n", RedactURL(r.Remote))
	}
	if rec == nil {
		b.WriteString("record: missing\n")
		fmt.Fprintf(&b, "next: %s\n", r.Next())
		return b.String()
	}
	if rec.ReferenceRepo != "" {
		fmt.Fprintf(&b, "reference: %s\n", RedactURL(rec.ReferenceRepo))
	}
	if rec.Live() {
		// A live project has no gates or milestones to speak of.
		fmt.Fprintf(&b, "mode: live, adopted at %s on %s\n", shortSHA(rec.Adoption.Commit), day(rec.Adoption.At))
		if r.BaseWarning != "" {
			b.WriteString("warning: " + r.BaseWarning + "\n")
		}
		if r.AsBuiltWarning != "" {
			b.WriteString("warning: " + r.AsBuiltWarning + "\n")
		}
		if r.AdoptionOrphan != "" {
			b.WriteString("warning: " + r.AdoptionOrphan + "\n")
		}
		if r.Moved != "" {
			b.WriteString("note: " + r.Moved + "\n")
		}
		b.WriteString("requests: " + requestsLine(rec.Requests, r.Started) + "\n")
		if len(rec.Initiatives) > 0 {
			b.WriteString("initiatives: " + initiativesLine(*rec, r.Initiatives) + "\n")
		}
		for _, q := range rec.Requests {
			if requestOpen(q.Status) && q.CheckoutWarning != "" {
				b.WriteString(oneLine(q.CheckoutWarning) + "\n")
			}
		}
	} else if r.adopting() {
		// An adoption runs no discovery gate and no milestone.
		stage := "adoption"
		if strings.HasPrefix(r.Stage, "adopt-") {
			stage = r.Stage
			if t := r.Latest[r.Stage]; t != nil && t.Status == task.Done {
				stage += " (done)"
			}
		}
		if rec.Pending > 0 {
			stage += fmt.Sprintf(" · records pending: %d (adopt finish commits them)", rec.Pending)
		}
		fmt.Fprintf(&b, "stage: %s\n", stage)
		if r.Moved != "" {
			b.WriteString("note: " + r.Moved + "\n")
		}
		r.writeAdoption(&b)
	} else {
		r.writeLifecycle(&b)
		r.writeAdoption(&b)
	}
	b.WriteString("changes: " + changesLine(rec.Changes) + "\n")
	b.WriteString("blockers: " + blockersLine(rec.Dependencies) + "\n")
	r.writeProcess(&b)
	r.writeTasks(&b, "runners", r.Runners)
	r.writeTasks(&b, "waiting on you", r.Waiting)
	if rec.ParallelWarning > 0 {
		fmt.Fprintf(&b, "active runners: %d (warning above %d)\n", r.Active, rec.ParallelWarning)
	} else {
		fmt.Fprintf(&b, "active runners: %d\n", r.Active)
	}
	fmt.Fprintf(&b, "records not yet committed: %d\n", rec.Pending)
	if rec.Live() && rec.Pending > 0 {
		// A live project has no gate outcome or milestone to commit them.
		fmt.Fprintf(&b, "warning: a live project's record changes are %s\n", liveCommitRoute(r.Name))
	}
	if rec.clipped > 0 {
		fmt.Fprintf(&b, "note: %d old decision entries will be shortened at the next commit\n", rec.clipped)
	}
	fmt.Fprintf(&b, "next: %s\n", r.Next())
	return b.String()
}

// adopting reports whether the project is being adopted: gaps imported,
// or an adoption audit run.
func (r Report) adopting() bool {
	return r.Record != nil && (r.Record.Adoption != nil || r.Latest[AdoptAuditStage] != nil)
}

// writeLifecycle writes the stage, gates, gate drift, re-approval and
// milestone lines of a project discovered from a brief.
func (r Report) writeLifecycle(b *strings.Builder) {
	rec := r.Record
	fmt.Fprintf(b, "stage: %s\n", r.Stage)
	fmt.Fprintf(b, "gates: spec %s · pack %s\n", gateLine(rec.Gates.Spec), gateLine(rec.Gates.Pack))
	for _, d := range r.Drift {
		b.WriteString("warning: " + d + "\n")
	}
	for _, w := range r.PlanWarnings {
		b.WriteString(w + "\n")
	}
	if rec.Reapproval.Needed {
		fmt.Fprintf(b, "re-approval needed before the next milestone: %s\n", orDash(oneLine(rec.Reapproval.Reason)))
	}
	b.WriteString("milestone: " + r.Milestone() + "\n")
	if r.Merged != "" && (r.Close == nil || r.Close.Status.Terminal() && r.Close.Status != task.Done) {
		fmt.Fprintf(b, "warning: the release of %s is merged into the default branch (%s) but the record says in progress; record it: %s\n",
			r.Running.ID, shortSHA(r.Merged), r.command("milestone done "+r.Running.ID, "--external --merged-commit "+r.Merged))
	}
	if r.Running != nil && len(r.Nodes) > 0 {
		parts := make([]string, 0, len(r.Nodes))
		for _, t := range r.Nodes {
			parts = append(parts, fmt.Sprintf("%s %s (%s)", strings.TrimPrefix(t.Stage, r.Running.ID+"/"), t.Status, t.ID))
		}
		b.WriteString("features: " + strings.Join(parts, " · ") + "\n")
	}
}

// writeAdoption writes the adoption under way of a project that is not
// live yet: an audit whose gaps are not imported, and the gaps, those not
// decided first.
func (r Report) writeAdoption(b *strings.Builder) {
	if r.Audit != nil {
		fmt.Fprintf(b, "adoption audit: %s is done; its gaps are not imported yet\n", r.Audit.ID)
	}
	a := r.Record.Adoption
	if a == nil {
		return
	}
	open := UndecidedGaps(*r.Record)
	parts := make([]string, 0, len(open))
	for _, g := range open {
		part := fmt.Sprintf("%s %s (recommended %s", g.ID, g.Area, g.Recommended)
		if v := oneLine(g.Proposed); v != "" {
			part += fmt.Sprintf(" %q", clip(v, 60))
		}
		if g.Human {
			part += ", for the user"
		}
		parts = append(parts, part+")")
	}
	if len(parts) == 0 {
		fmt.Fprintf(b, "adoption gaps: %d, all decided\n", len(a.Gaps))
		baseline := "not committed"
		if r.Baseline {
			baseline = "committed"
		}
		fmt.Fprintf(b, "adoption baseline: %s %s\n", AdoptionPath, baseline)
		return
	}
	fmt.Fprintf(b, "adoption gaps: %d, %d undecided: %s\n", len(a.Gaps), len(open), capped(parts))
}

// adoptNext is the next step of a project whose adoption is under way,
// with every imported gap decided: apply the decisions and the handbook
// layout, the process standard, the reverse docs and the baseline, then
// finish.
func (r Report) adoptNext() string {
	switch {
	case r.ApplyErr != "":
		return oneLine(r.ApplyErr)
	case len(r.Apply) > 0 || r.Record.Handbook < HandbookVersion:
		what := "the handbook layout"
		if len(r.Apply) > 0 {
			what = fmt.Sprintf("the decided values of %s and the handbook layout", strings.Join(r.Apply, ", "))
		}
		return fmt.Sprintf("apply %s on a branch other than the base, after a dry run: hrk project adopt apply %s --dry-run, then hrk project adopt apply %s",
			what, r.Name, r.Name)
	}
	// A missing file is created at the end; the docs and baseline come
	// first.
	if next := r.processNext(); next != "" && (r.Baseline || r.Process == nil || !r.Process.filesOnly()) {
		return next
	}
	if !r.Baseline {
		baseline := fmt.Sprintf("hrk project run %s --project %s", AdoptBaselineStage, r.Name)
		if t := r.Latest[AdoptBaselineStage]; t != nil {
			return fmt.Sprintf("HEAD holds no %s, and the baseline runner %s is %s: read its report (hrk show %s), then run it again on this branch: %s",
				AdoptionPath, t.ID, t.Status, t.ID, baseline)
		}
		if r.Latest[AdoptDocsStage] == nil {
			return fmt.Sprintf("write the reverse docs, then the adoption baseline, on a branch other than the base: hrk project run %s --project %s, then %s (it waits for the docs runner)",
				AdoptDocsStage, r.Name, baseline)
		}
		return fmt.Sprintf("record the adoption baseline on this branch: %s", baseline)
	}
	return fmt.Sprintf("once hrk project check %s lists no missing required item, make it live on a branch other than the base: hrk project adopt finish %s",
		r.Name, r.Name)
}

// writeProcess writes the process checklist: a summary line, then each
// missing item and each file the scaffold milestone writes.
func (r Report) writeProcess(b *strings.Builder) {
	switch {
	case r.ProcessErr != "":
		fmt.Fprintf(b, "process: cannot be read: %s\n", oneLine(r.ProcessErr))
		return
	case r.Process == nil:
		return
	}
	fmt.Fprintf(b, "process: %s\n", r.Process.Summary())
	for _, line := range r.Process.Lines() {
		fmt.Fprintf(b, "  %s\n", line)
	}
	if r.Record != nil && r.Record.Live() {
		fmt.Fprintf(b, "new request cards (%s): %s\n", RequestsKey, r.Process.Requests.RequestCardPath("<KEY>"))
	}
}

// processNext is the step that fills the process standard while it misses
// a required item, else "".
func (r Report) processNext() string {
	switch {
	case r.ProcessErr != "":
		return fmt.Sprintf("fix %s, which cannot be read (%s); hrk project check %s shows it again", ProcessPath, oneLine(r.ProcessErr), r.Name)
	case r.Process == nil || r.Process.Err() == nil:
		return ""
	case r.Process.Team == "":
		return fmt.Sprintf("ask the user for the team size (%s), then record it: %s", TeamHelp, r.Process.SetCommand())
	}
	keys := []string{}
	missing := r.Process.Required()
	for _, g := range missing {
		keys = append(keys, g.Item.Key)
	}
	return fmt.Sprintf("the process standard misses %d required item(s) (%s): %s",
		len(keys), strings.Join(keys, ", "), r.Process.fillSteps(missing, ", recommended ones too,"))
}

// changesLine lists the change requests not yet done, rejected or moved
// to the backlog: "CR-1 open (t7) · CR-2 scope next M2".
func changesLine(changes []Change) string {
	var parts []string
	for _, c := range changes {
		if c.Status != ChangeOpen && c.Status != ChangeNow && c.Status != ChangeNext {
			continue
		}
		words := []string{c.ID}
		if c.Class != "" {
			words = append(words, c.Class)
		}
		words = append(words, c.Status)
		if c.Blocking {
			words = append(words, "blocking")
		}
		if c.Milestone != "" {
			words = append(words, c.Milestone)
		}
		if c.Status == ChangeOpen && c.Task != "" {
			words = append(words, "("+c.Task+")")
		}
		parts = append(parts, strings.Join(words, " "))
	}
	return capped(parts)
}

// blockersLine lists the dependencies that are not ready.
func blockersLine(deps []Dependency) string {
	var parts []string
	for _, d := range deps {
		if d.Status == DependencyReady {
			continue
		}
		notes := []string{orDash(d.Status)}
		if d.Owner != "" {
			notes = append(notes, oneLine(d.Owner))
		}
		if d.Milestone != "" {
			notes = append(notes, "needed by "+d.Milestone)
		}
		parts = append(parts, fmt.Sprintf("%s %s (%s)", d.ID, oneLine(d.Name), strings.Join(notes, ", ")))
	}
	return capped(parts)
}

// capped joins at most statusListCap parts on one line, or says none.
func capped(parts []string) string {
	switch n := len(parts); {
	case n == 0:
		return "none"
	case n > statusListCap:
		return strings.Join(parts[:statusListCap], " · ") + fmt.Sprintf(" · and %d more", n-statusListCap)
	}
	return strings.Join(parts, " · ")
}

// Milestone describes the current milestone in a few words.
func (r Report) Milestone() string {
	if r.Record == nil {
		return "-"
	}
	m := currentMilestone(*r.Record)
	if m == nil {
		return "none yet"
	}
	return fmt.Sprintf("%s %s (%s)", m.ID, oneLine(m.Title), orDash(m.Status))
}

func (r Report) writeTasks(b *strings.Builder, label string, list []*task.Task) {
	if len(list) == 0 {
		fmt.Fprintf(b, "%s: none\n", label)
		return
	}
	fmt.Fprintf(b, "%s:\n", label)
	for i, t := range list {
		if i == statusListCap {
			fmt.Fprintf(b, "  and %d more\n", len(list)-i)
			break
		}
		fmt.Fprintf(b, "  %s\n", r.taskLine(t))
	}
}

// taskLine is "t3 needs-human 12m · write spec · Q: A or B?".
func (r Report) taskLine(t *task.Task) string {
	parts := []string{t.ID + " " + string(t.Status)}
	if t.Status == task.NeedsHuman || t.Status == task.Held {
		if !t.UpdatedAt.IsZero() && r.Now.After(t.UpdatedAt) {
			parts[0] += " " + r.Now.Sub(t.UpdatedAt).Round(time.Minute).String()
		}
	}
	if t.Stage != "" {
		parts = append(parts, "stage "+t.Stage)
	}
	if t.Title != "" {
		parts = append(parts, oneLine(t.Title))
	}
	if t.Status == task.Held && t.HoldReason != "" {
		parts = append(parts, "for: "+oneLine(t.HoldReason))
	}
	switch {
	case t.Status == task.NeedsHuman && t.Question != "":
		parts = append(parts, "Q: "+oneLine(t.Question))
	case t.Status == task.NeedsHuman && t.Error != "":
		parts = append(parts, "waits on the "+t.Error+" dialog in its tab")
	}
	return strings.Join(parts, " · ")
}

// Next is the one step the report recommends. The rules are checked in
// order and the first that applies wins.
func (r Report) Next() string {
	rec := r.Record
	switch {
	case r.Reserved:
		return fmt.Sprintf("wait for hrk new to finish; if it was interrupted, drop the project with: hrk project forget %s, then run new again", r.Name)
	case rec == nil:
		return fmt.Sprintf("the kit has no record of %s; import it again with: hrk project forget %s && hrk project register %s --name %s",
			r.Name, r.Name, shellCommand([]string{r.Path}), r.Name)
	case r.PathMissing:
		return fmt.Sprintf("the folder %s is gone; move it back, or drop the project with: hrk project forget %s", r.Path, r.Name)
	case len(r.Waiting) > 0:
		t := r.Waiting[0]
		more := ""
		if n := len(r.Waiting) - 1; n > 0 {
			more = fmt.Sprintf(" (%d more waiting)", n)
		}
		switch {
		case t.Status == task.Held && t.HoldReason != "":
			return fmt.Sprintf("release %s once this is settled: %s; then: hrk release %s%s", t.ID, oneLine(t.HoldReason), t.ID, more)
		case t.Status == task.Held:
			return fmt.Sprintf("release %s when it may start: hrk release %s%s", t.ID, t.ID, more)
		case t.Question != "":
			return fmt.Sprintf("answer %s: hrk answer %s \"<answer>\"%s", t.ID, t.ID, more)
		default:
			return fmt.Sprintf("answer the dialog of %s in its tab: hrk focus %s%s", t.ID, t.ID, more)
		}
	case r.Decide != nil:
		return fmt.Sprintf("%s's impact is in %s: ask the user, then record the decision: %s",
			r.Decide.ID, orDash(r.Decide.Path), r.command("cr decide "+strings.TrimPrefix(r.Decide.ID, "CR-")+" <now|next|backlog|reject>", ""))
	case len(r.Runners) > 0:
		return fmt.Sprintf("wait for the %d runner(s) at work: hrk wait", len(r.Runners))
	case rec.Live():
		return r.liveNext()
	case r.Audit != nil:
		return fmt.Sprintf("read the audit.md %s wrote, then import its gaps: %s", r.Audit.ID, ImportGapsCommand(r.Name, AuditGapsPath(r.Audit)))
	case rec.Adoption == nil && r.Latest[AdoptAuditStage] != nil:
		// The audit ended without done: the project is being adopted, not
		// discovered from a brief.
		t := r.Latest[AdoptAuditStage]
		return fmt.Sprintf("the adoption audit %s is %s and wrote no gaps to import: read why (hrk show %s), then run it again: hrk project run %s --project %s",
			t.ID, t.Status, t.ID, AdoptAuditStage, r.Name)
	case len(UndecidedGaps(*rec)) > 0:
		return GapsNext(*rec)
	case rec.Adoption != nil:
		return r.adoptNext()
	case rec.Gates.Spec.Status != GateApproved:
		return r.specNext()
	case rec.Gates.Pack.Status != GateApproved && !rec.Gates.Pack.Waived:
		return r.packNext()
	}
	if next := r.milestoneNext(); next != "" {
		return next
	}
	return fmt.Sprintf("spawn a runner for the next piece of work: hrk spawn --project %s --stdin", r.Name)
}

// liveNext is the next step of a live project with no runner at work and
// nothing waiting on the user: fill the process standard while it misses
// a required item, else take the next request.
func (r Report) liveNext() string {
	if r.AdoptionUnmerged != "" {
		return r.AdoptionUnmerged
	}
	if next := r.processNext(); next != "" {
		return next
	}
	i := slices.IndexFunc(r.Initiatives, func(g InitiativeGate) bool { return g.Waiting() })
	switch q := r.Drafted; {
	case q != nil && largeRequest(firstOf(r.DraftReport.Class, q.Class), firstOf(r.DraftReport.Route, q.Route)):
		class, route := firstOf(r.DraftReport.Class, q.Class), firstOf(r.DraftReport.Route, q.Route)
		return fmt.Sprintf("the draft card of request %s is in the out folder of %s (hrk show %s) and %s, so its work goes to a delta pack: ask the user its open questions in one round, then: %s, or record hrk project request set %s backlog|rejected --project %s",
			q.Key, r.DraftTask, r.DraftTask, initiativeWhy(*q, class, route), initiativeNext(r.Record, *q, class, route, r.Name), q.Key, r.Name)
	case q != nil:
		return fmt.Sprintf("the draft card of request %s is in the out folder of %s (hrk show %s): ask the user its open questions in one round, then start its work with the answers: hrk project request start %s --project %s --stdin, or record hrk project request set %s backlog|rejected --project %s",
			q.Key, r.DraftTask, r.DraftTask, q.Key, r.Name, q.Key, r.Name)
	case i >= 0:
		g := r.Initiatives[i]
		return fmt.Sprintf("the delta pack of initiative %s is committed at %s: ask the user to read it, then record their decision: hrk project initiative approve|changes|reject %s --by <name> --project %s",
			g.Initiative.Slug, g.Gate.Layout.File(g.Gate.Committed), g.Initiative.Slug, r.Name)
	case r.initiativeNext() != "":
		return r.initiativeNext()
	case r.Ready != nil && r.Ready.Class == ClassScope:
		epic := r.Ready.Initiative
		if in, err := findInitiative(r.Record, r.Ready.Initiative); err == nil {
			epic = in.Epic
		}
		return fmt.Sprintf("request %s changes the approved scope of initiative %s: have its next delta pack take the change in: hrk project initiative pack %s --project %s --stdin",
			r.Ready.Key, r.Ready.Initiative, epic, r.Name)
	case r.Ready != nil && strings.HasPrefix(r.Ready.Route, routeInitiative):
		return fmt.Sprintf("request %s is ready for initiative %s: start its delta pack: hrk project initiative pack %s --project %s",
			r.Ready.Key, strings.TrimPrefix(r.Ready.Route, routeInitiative), r.Ready.Key, r.Name)
	case r.Ready != nil:
		return fmt.Sprintf("request %s is ready (%s, %s): start its work on its own branch: hrk project request start %s --project %s",
			r.Ready.Key, orDash(r.Ready.Class), orDash(r.Ready.Route), r.Ready.Key, r.Name)
	case r.Stalled != nil && IsPhaseRequest(*r.Record, *r.Stalled) && r.StalledTask.Status != task.Done:
		return fmt.Sprintf("the runner %s of request %s, a phase of initiative %s, ended %s (hrk show %s), which blocks the phases after it: run the initiative again: hrk project initiative run %s --project %s",
			r.StalledTask.ID, r.Stalled.Key, r.Stalled.Initiative, r.StalledTask.Status, r.StalledTask.ID, r.Stalled.Initiative, r.Name)
	case r.InReview != nil && IsPhaseRequest(*r.Record, *r.InReview):
		return fmt.Sprintf("request %s, a phase of initiative %s, is in review on branch %s: merge it through your pull request; cleanup then marks it merged (hrk cleanup), or record it: hrk project request set %s merged --project %s. Once every phase is merged: hrk project initiative close %s --project %s",
			r.InReview.Key, r.InReview.Initiative, orDash(r.InReview.Branch), r.InReview.Key, r.Name, r.InReview.Initiative, r.Name)
	case r.Stalled != nil && r.StalledTask.Status == task.Done:
		return fmt.Sprintf("request %s is in-progress with a done work runner %s: its move to in-review failed. Merge branch %s through your pull request, then record it: hrk project request set %s merged --project %s; or start it again on a new branch: hrk project request start %s --project %s --branch <branch>, or record hrk project request set %s backlog|rejected --project %s",
			r.Stalled.Key, r.StalledTask.ID, orDash(r.Stalled.Branch), r.Stalled.Key, r.Name, r.Stalled.Key, r.Name, r.Stalled.Key, r.Name)
	case r.Stalled != nil:
		return fmt.Sprintf("the runner %s of request %s ended %s (hrk show %s): start it again on a new branch: hrk project request start %s --project %s --branch <branch>, or record hrk project request set %s backlog|rejected --project %s",
			r.StalledTask.ID, r.Stalled.Key, r.StalledTask.Status, r.StalledTask.ID, r.Stalled.Key, r.Name, r.Stalled.Key, r.Name)
	case r.InReview != nil:
		return fmt.Sprintf("request %s is in review on branch %s: merge it through your pull request; cleanup then marks it merged (hrk cleanup), or record it: hrk project request set %s merged --project %s. If the pull request was closed or the review rejected the work, start it again on a new branch: hrk project request start %s --project %s --branch <branch>, or record hrk project request set %s backlog|rejected --project %s",
			r.InReview.Key, orDash(r.InReview.Branch), r.InReview.Key, r.Name, r.InReview.Key, r.Name, r.InReview.Key, r.Name)
	}
	return fmt.Sprintf("no request waits; take the next one by its ticket key: %s", requestHint(r.Name))
}

// initiativeNext is the next step of the first initiative whose gate
// passed and that is not closed, measured against the phases of its
// approved pack: run its phases when none has a request yet, close it
// once every one has a merged request and no phase the pack dropped is
// unfinished; "" otherwise.
func (r Report) initiativeNext() string {
	for _, g := range r.Initiatives {
		if g.Status() != GateApproved || !g.Passed() || len(g.Phases) == 0 {
			continue
		}
		slug := g.Initiative.Slug
		started, merged := 0, 0
		for _, ph := range g.Phases {
			q, err := findRequest(r.Record, ph.Ticket)
			if err != nil || q.Initiative != slug || !IsPhaseRequest(*r.Record, *q) {
				continue
			}
			started++
			if q.Status == RequestMerged || q.Status == RequestReleased {
				merged++
			}
		}
		switch {
		case started == 0:
			return fmt.Sprintf("the pack of initiative %s is approved: run its phases: hrk project initiative run %s --project %s", slug, slug, r.Name)
		case merged == len(g.Phases) && len(droppedPhases(*r.Record, slug, g.Phases, r.Name, nil)) == 0:
			return fmt.Sprintf("every phase request of initiative %s is merged: close it: hrk project initiative close %s --project %s", slug, slug, r.Name)
		}
	}
	return ""
}

// milestoneNext is the next step once the pack is approved or waived, or
// "" when the roadmap holds nothing to do.
func (r Report) milestoneNext() string {
	rec := r.Record
	m := r.Running
	if m == nil && importsOnStart(*rec) {
		return r.waivedNext()
	}
	if m == nil {
		for _, next := range rec.Milestones {
			if next.Status == MilestoneDone {
				continue
			}
			if rec.Reapproval.Needed {
				return fmt.Sprintf("the pack needs a new approval before %s starts: %s, then approve it", next.ID, r.command("run pack", ""))
			}
			if next.ID == ScaffoldMilestone && r.processNext() != "" {
				return fmt.Sprintf("before %s starts, %s", next.ID, r.processNext())
			}
			return fmt.Sprintf("start %s %s: %s", next.ID, oneLine(next.Title), r.command("milestone start "+next.ID, ""))
		}
		return ""
	}
	first := r.Latest[FirstStage(m.ID)]
	switch {
	case first == nil:
		return fmt.Sprintf("%s is in progress without a runner; start it: %s", m.ID, r.command("milestone start "+m.ID, ""))
	case first.Status != task.Done:
		return fmt.Sprintf("%s's runner %s %s; run it again: %s", m.ID, first.ID, first.Status, r.command("milestone start "+m.ID, ""))
	case m.ID == ScaffoldMilestone && r.Close == nil:
		branch := "its branch"
		if first.Worktree != nil {
			branch = first.Worktree.Branch
		}
		return fmt.Sprintf("%s's scaffold is done in %s: review %s", m.ID, first.ID, branch)
	case m.ID == ScaffoldMilestone:
	case r.PlanErr != "":
		return fmt.Sprintf("the plan of %s cannot be chained (%s); ask %s to fix it: hrk send %s \"<what to fix>\"",
			m.ID, oneLine(r.PlanErr), first.ID, first.ID)
	case len(r.Unanswered) > 0:
		return fmt.Sprintf("the plan of %s leaves %d open question(s) unanswered; ask %s to answer each with the recommended option: hrk send %s \"answer every open question in %s with its recommended option, commit and report again\"",
			m.ID, len(r.Unanswered), first.ID, first.ID, MilestonePlanPath(m.ID))
	case len(r.Nodes) == 0:
		return fmt.Sprintf("plan of %s done: read its decisions in %s, then chain its features: %s",
			m.ID, MilestonePlanPath(m.ID), r.command("milestone chain "+m.ID, ""))
	}
	for _, t := range r.Nodes {
		if t != r.Close && (t.Status == task.Failed || t.Status == task.Stopped) {
			return fmt.Sprintf("%s of %s %s; fix the cause, then run the chain again: %s", t.ID, t.Stage, t.Status, r.command("milestone chain "+m.ID, ""))
		}
	}
	if c := r.Close; c != nil {
		switch {
		case r.CloseStale:
			return fmt.Sprintf("%s was reopened after %s was merged; once the fixes are on the branch the release came from, prepare a new release: %s",
				m.ID, m.Branch, r.command("milestone close "+m.ID, ""))
		case c.Status == task.Done:
			return fmt.Sprintf("the release of %s is ready on %s: merge it into the default branch through your pull request, pull, then: %s",
				m.ID, orDash(taskBranch(c)), r.command("milestone done "+m.ID, ""))
		case c.Status == task.Failed || c.Status == task.Stopped:
			return fmt.Sprintf("the close runner %s of %s %s; fix the cause, then run it again: %s", c.ID, m.ID, c.Status, r.command("milestone close "+m.ID, ""))
		}
	}
	return fmt.Sprintf("every feature runner of %s is done", m.ID)
}

// waivedNext is the next step while the pack is waived and the record
// holds no roadmap: start the scaffold milestone M0, then write the
// roadmap proposal, which the next milestone start imports.
func (r Report) waivedNext() string {
	rec := r.Record
	scaffoldDone := len(rec.Milestones) > 0 && rec.Milestones[0].Status == MilestoneDone
	switch {
	case rec.Reapproval.Needed:
		return fmt.Sprintf("the pack needs a new approval before the next milestone starts: %s, then approve it", r.command("run pack", ""))
	case !scaffoldDone && r.processNext() != "":
		return fmt.Sprintf("before %s starts, %s", ScaffoldMilestone, r.processNext())
	case !scaffoldDone:
		return fmt.Sprintf("start the scaffold milestone %s: %s; later milestones need the roadmap (%s), which a milestone start imports",
			ScaffoldMilestone, r.command("milestone start "+ScaffoldMilestone, ""), r.command("run roadmap", ""))
	case !r.done("roadmap"):
		return fmt.Sprintf("%s is done and there is no roadmap yet: write the roadmap proposal: %s; the next milestone start imports it",
			ScaffoldMilestone, r.command("run roadmap", ""))
	}
	return fmt.Sprintf("start M1; the start imports the committed roadmap proposal first: %s", r.command("milestone start M1", ""))
}

// ActiveRunners counts the runners of project name that may be working
// right now: starting, running, or waiting on a human in their tab.
// Queued and held tasks do not count.
func ActiveRunners(tasks []*task.Task, name string) int {
	n := 0
	for _, t := range tasks {
		if t.Project == name && runnerActive(t.Status) {
			n++
		}
	}
	return n
}

// ParallelNote is the soft warning printed after a project spawn when more
// of its runners are active than its record's parallelWarning, or "" when
// there are not, or the warning is off (0). It never blocks anything.
func ParallelNote(rec Record, tasks []*task.Task) string {
	n := ActiveRunners(tasks, rec.Name)
	if rec.ParallelWarning <= 0 || n <= rec.ParallelWarning {
		return ""
	}
	return fmt.Sprintf("note: %d runners of %s are active (warning above %d); nothing was blocked", n, rec.Name, rec.ParallelWarning)
}

// laterStages run between the spec and the pack, in the order status
// suggests them.
var laterStages = []string{"ux", "design", "architecture", "roadmap"}

// specNext is the next step before the spec is approved.
func (r Report) specNext() string {
	spec := r.Latest["spec"]
	switch {
	case spec != nil && spec.Status == task.Done && r.revised(spec, r.Record.Gates.Spec) && r.processNext() != "":
		return "spec done; before it can be approved, " + r.processNext()
	case spec != nil && spec.Status == task.Done && r.revised(spec, r.Record.Gates.Spec):
		return fmt.Sprintf("spec done: ask the user to approve it, then record the outcome: %s (or %s --stdin with the feedback)",
			r.command("approve spec", "--by NAME"), r.command("changes spec", ""))
	case spec != nil && spec.Status == task.Done:
		return fmt.Sprintf("revise the spec with the feedback: %s", r.command("run spec", "--stdin"))
	case spec != nil && spec.Status.Terminal():
		return fmt.Sprintf("the spec runner %s %s; run it again: %s", spec.ID, spec.Status, r.command("run spec", ""))
	case r.done("intake"):
		return fmt.Sprintf("write the spec from the brief summary: %s", r.command("run spec", ""))
	}
	return fmt.Sprintf("start discovery from the brief in %s: %s", BriefDir, r.command("run intake", ""))
}

// packNext is the next step after the spec is approved and before the pack
// is approved or waived.
func (r Report) packNext() string {
	pack := r.Latest["pack"]
	switch {
	case pack != nil && pack.Status == task.Done && r.revised(pack, r.Record.Gates.Pack):
		return fmt.Sprintf("pack done: share pack.html / pack.pdf from %s/ with the stakeholders, then record the outcome: %s (or %s --stdin, or %s --note WHY)",
			ApprovalDir, r.command("approve pack", "--by NAME"), r.command("changes pack", ""), r.command("reject pack", ""))
	case pack != nil && pack.Status == task.Done:
		return fmt.Sprintf("revise the pack with the feedback: %s", r.command("run pack", "--stdin"))
	}
	for _, stage := range laterStages {
		if !r.done(stage) {
			return fmt.Sprintf("run the next discovery stage: %s (chain the others with --after)", r.command("run "+stage, ""))
		}
	}
	return fmt.Sprintf("assemble the stakeholder approval pack: %s", r.command("run pack", ""))
}

// revised reports whether t finished after the gate's last outcome, so it
// holds a version still waiting for one.
func (r Report) revised(t *task.Task, g Gate) bool {
	return g.Status == "" || g.At.IsZero() || t.FinishedAt.After(g.At)
}

func (r Report) done(stage string) bool {
	t := r.Latest[stage]
	return t != nil && t.Status == task.Done
}

// command spells a project subcommand for this project.
func (r Report) command(sub, extra string) string {
	c := "hrk project " + sub + " --project " + r.Name
	if extra != "" {
		c += " " + extra
	}
	return c
}

// Origin returns the URL of the repository's origin remote, or "" when it
// has none or cannot be read. Print it through RedactURL.
func Origin(ctx context.Context, dir string) string {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "config", "--get", "remote.origin.url").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// largeRequest reports whether a request of class on route goes to an
// initiative rather than to one runner.
func largeRequest(class, route string) bool {
	return class == "large" || strings.HasPrefix(route, routeInitiative)
}

// initiativeWhy says why request q, of class on route, goes to an
// initiative: it is large, or it changes the scope of one.
func initiativeWhy(q Request, class, route string) string {
	if class == ClassScope {
		return "it changes the approved scope of initiative " + orDash(q.Initiative)
	}
	return fmt.Sprintf("it is %s on route %s", orDash(class), orDash(route))
}

// initiativeNext names the commands that take request q of project name,
// of class on route, to a delta pack. A scope change goes to the next pack
// of the initiative it changes, which initiative pack names by that
// initiative's epic. Other work gets its own initiative: initiative pack
// takes a request ready or in progress on route initiative:<slug>, so an
// intake request is made ready on that route first.
func initiativeNext(rec *Record, q Request, class, route, name string) string {
	if class == ClassScope {
		epic := "<epic KEY>"
		if in, err := findInitiative(rec, q.Initiative); err == nil {
			epic = in.Epic
		}
		return fmt.Sprintf("hrk project initiative pack %s --project %s --stdin", epic, name)
	}
	pack := fmt.Sprintf("hrk project initiative pack %s --project %s", q.Key, name)
	if q.Status != RequestIntake && q.Status != RequestBacklog && q.Status != RequestRejected {
		return pack
	}
	set := fmt.Sprintf("hrk project request set %s ready --project %s", q.Key, name)
	if !strings.HasPrefix(route, routeInitiative) {
		set = fmt.Sprintf("hrk project request set %s ready --route %s<slug> --project %s", q.Key, routeInitiative, name)
	}
	return set + ", then " + pack
}

// stalledRequest returns the first request in progress whose work runner,
// its latest task, ended, and that runner: without done, or done while
// the request failed to move to in-review.
func stalledRequest(rec Record, tasks []*task.Task) (*Request, *task.Task) {
	for i, q := range rec.Requests {
		if q.Status != RequestInProgress {
			continue
		}
		if t := taskByID(tasks, q.LastTask()); t != nil && t.Stage != RequestStage && t.Status.Terminal() {
			return &rec.Requests[i], t
		}
	}
	return nil, nil
}

// taskByID returns the task of tasks with id, or nil.
func taskByID(tasks []*task.Task, id string) *task.Task {
	for _, t := range tasks {
		if id != "" && t.ID == id {
			return t
		}
	}
	return nil
}
