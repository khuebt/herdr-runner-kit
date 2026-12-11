package project

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/khuebt/herdr-runner-kit/internal/state"
)

// DiscoveryStages are the stages that discover a project from its brief,
// up to the approval pack. A live project runs none of them.
var DiscoveryStages = []string{"intake", "spec", "ux", "design", "architecture", "roadmap", GatePack}

// IsDiscoveryStage reports whether stage is one of DiscoveryStages.
func IsDiscoveryStage(stage string) bool { return slices.Contains(DiscoveryStages, stage) }

// LiveRefusedStage reports whether project run refuses stage on a live
// project: a discovery stage, the change request stage, graduation or an
// adoption stage, whose audit, docs and baseline come before the project
// goes live.
func LiveRefusedStage(stage string) bool {
	return IsDiscoveryStage(stage) || stage == "change" || stage == GraduateStage || stage == AdoptAuditStage || adoptWritesHandbook(stage)
}

// baseBranchKey is the process value naming the branch merged work lands
// on, which a live project never commits to directly.
const baseBranchKey = "branch.base"

// refuseLive refuses what, a step of the lifecycle of a project discovered
// from a brief, on a live project. A live project runs no spec or pack gate
// outcome, milestone or graduation: its work arrives as requests, and
// large work goes to initiatives, each with its own delta pack and gate.
// Planned milestones of a project adopted while they were planned stay in
// the record, unrun.
func refuseLive(rec Record, what string) error {
	if !rec.Live() {
		return nil
	}
	return fmt.Errorf("%s is a live project: %s does not apply to it, since a live project has no spec or pack, runs no milestone (planned ones stay in the record, unrun) and does not graduate; take the work as a request by its ticket key: %s, and large work as an initiative with its own delta pack: hrk project initiative pack <KEY> --project %s",
		rec.Name, what, requestHint(rec.Name), rec.Name)
}

// liveStageError refuses a stage that project run starts on a live
// project: the discovery stages, which a live repository's docs stand in
// for, the change request stage, which requests replace, and graduation,
// which builds on them. The request and delta-pack stages run on live
// projects only.
func liveStageError(rec Record, s Stage) error {
	if s.Name == RequestStage || s.Name == DeltaPackStage {
		return requireLive(rec)
	}
	if !rec.Live() || s.Milestone {
		return nil
	}
	if s.Name == "change" {
		return fmt.Errorf("%s is a live project, so it takes no change request against an approved scope: requests replace change requests on a live project; take one by its ticket key: %s",
			rec.Name, requestHint(rec.Name))
	}
	return fmt.Errorf("%s is a live project: it was adopted with its repository's docs in place of a spec and pack, so stage %s does not run; take the work as a request by its ticket key: %s",
		rec.Name, s.Name, requestHint(rec.Name))
}

// requestHint is the command that takes in a request on live project name.
func requestHint(name string) string {
	return fmt.Sprintf("hrk project request <KEY> --project %s --stdin", name)
}

// liveBase returns the branch a live project's merged work lands on: the
// process value branch.base when it records one, else the branch origin's
// HEAD names, else a local main or master, as DefaultBranch finds it. A
// base it cannot tell, or a branch.base that is not a branch name or names
// no local branch, is an error that says how to put it right: the caller
// refuses rather than commit unprotected.
func liveBase(ctx context.Context, root, name string, values map[string]string) (string, error) {
	record := fmt.Sprintf("record the right one on a branch other than the base: hrk project process set --project %s %s=<branch>", name, baseBranchKey)
	if b := strings.TrimSpace(values[baseBranchKey]); b != "" {
		if err := CheckBranchName(b); err != nil {
			return "", fmt.Errorf("%s %w; %s", baseBranchKey, err, record)
		}
		if localBranch(ctx, root, b) {
			return b, nil
		}
		if _, err := git(ctx, root, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+b); err == nil {
			return "", fmt.Errorf("%s names %s, which is on origin but not a local branch of %s; create it: git -C %s branch %s %s, then retry, or %s",
				baseBranchKey, b, root, shellCommand([]string{root}), shellCommand([]string{b}), shellCommand([]string{"origin/" + b}), record)
		}
		return "", fmt.Errorf("%s names %s, which is not a local branch of %s; %s", baseBranchKey, b, root, record)
	}
	if ref, err := git(ctx, root, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if b, ok := strings.CutPrefix(ref, "origin/"); ok && b != "" {
			return b, nil
		}
	}
	for _, b := range []string{"main", "master"} {
		if localBranch(ctx, root, b) {
			return b, nil
		}
	}
	return "", fmt.Errorf("no %s is recorded, origin's HEAD names no branch and %s has no local main or master; %s", baseBranchKey, root, record)
}

// committedBase is liveBase from the process standard committed at HEAD
// of root.
func committedBase(ctx context.Context, root, name string) (string, error) {
	values, err := CommittedProcess(ctx, root)
	if err != nil {
		return "", fmt.Errorf("the kit cannot read %s for %s: %w", ProcessPath, baseBranchKey, err)
	}
	return liveBase(ctx, root, name, values)
}

// BaseWarning says why the kit does not know the base branch of live
// project rec in root, so every commit point refuses; "" when it knows it
// or the project is not live.
func BaseWarning(ctx context.Context, root string, rec Record) string {
	if !rec.Live() {
		return ""
	}
	if _, err := committedBase(ctx, root, rec.Name); err != nil {
		return fmt.Sprintf("the kit does not know the base branch of %s, so every commit point refuses: %v", rec.Name, err)
	}
	return ""
}

// AdoptionUnmerged says, as the step to take, that the base branch of
// live project rec in root lacks the adoption baseline while HEAD or a
// local branch holds it, so the adoption's branch is not merged yet and
// every request, cut from the base, would miss the process standard and
// the handbook; "" when the base holds it, no local ref does (a project
// live since before the baseline existed), the project is not live or the
// base is unknown.
func AdoptionUnmerged(ctx context.Context, root string, rec Record) string {
	if !rec.Live() {
		return ""
	}
	base, err := committedBase(ctx, root, rec.Name)
	if err != nil || refHolding(ctx, root, AdoptionPath, base, "origin/"+base) != "" {
		return ""
	}
	from := ""
	if refHolding(ctx, root, AdoptionPath, "HEAD") != "" {
		from = "the branch adopt finish committed on"
		if b := HeadBranch(ctx, root); b != "" && b != base {
			from = b
		}
	}
	if from == "" {
		branches, _ := git(ctx, root, "for-each-ref", "--format=%(refname:short)", "refs/heads")
		for _, b := range strings.Fields(branches) {
			if b != base && refHolding(ctx, root, AdoptionPath, b) != "" {
				from = b
				break
			}
		}
	}
	if from == "" {
		return ""
	}
	return fmt.Sprintf("merge %s into %s through its pull request: %s lacks %s, and every request's branch is cut from %s", from, base, base, AdoptionPath, base)
}

// checkLiveBase refuses a commit into the main checkout of a live project
// while it is on the base branch, which takes merged work only, or on a
// detached HEAD, where the commit would land on no branch, and says how to
// create a branch for the commit. It also refuses while the kit cannot
// tell the base branch. A project that is not live passes.
func checkLiveBase(ctx context.Context, root string, rec Record, hint ...branchHint) error {
	if !guarded(rec) {
		return nil
	}
	values, err := CommittedProcess(ctx, root)
	if err != nil {
		return fmt.Errorf("%s and the kit cannot read %s for %s, so it does not know the base branch it must not commit to: %w",
			liveSubject(rec), ProcessPath, baseBranchKey, err)
	}
	return checkLiveBaseWith(ctx, root, rec, values, hint...)
}

// checkLiveBaseWith is checkLiveBase with the process values given, such
// as the ones process set is about to record.
func checkLiveBaseWith(ctx context.Context, root string, rec Record, values map[string]string, hint ...branchHint) error {
	if !guarded(rec) {
		return nil
	}
	var h branchHint
	if len(hint) > 0 {
		h = hint[0]
	}
	head, err := git(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	base, berr := liveBase(ctx, root, rec.Name, values)
	if berr == nil {
		h.from = startPoint(ctx, root, base)
	}
	branchCmd := h.command(root, values)
	if err != nil || head == "" {
		return fmt.Errorf("%s and its main checkout %s is on a detached HEAD, where a commit lands on no branch; create a branch for this commit first: %s, then retry",
			liveSubject(rec), root, branchCmd)
	}
	if !wentLive(rec) && strings.TrimSpace(values[baseBranchKey]) == "" {
		// An adoption records its base before its first commit: a guess,
		// such as a stale local master, let a commit land on develop.
		return fmt.Errorf("%s and no %s is recorded, so the kit does not know the base branch it must not commit to and does not guess it during an adoption; record it from a branch other than the base: hrk project process set --project %s %s=<branch>, or decide the audit's gap that names it, then retry",
			liveSubject(rec), baseBranchKey, rec.Name, baseBranchKey)
	}
	if berr != nil {
		return fmt.Errorf("%s and the kit does not know the base branch it must not commit to: %w", liveSubject(rec), berr)
	}
	if head == base {
		return fmt.Errorf("%s and its main checkout %s is on the base branch %s, which takes merged work only; create a branch for this commit first: %s, then retry",
			liveSubject(rec), root, base, branchCmd)
	}
	if why := sharedBranch(head, values); why != "" && (!h.release || !releaseBranch(head, values)) {
		return fmt.Errorf("%s and its main checkout %s is on %s, a shared branch (%s) that takes merged work only; create a branch for this commit first: %s, then retry",
			liveSubject(rec), root, head, why, branchCmd)
	}
	return nil
}

// guarded reports whether the commit points of rec's project refuse the
// shared branches: a live project, and one whose adoption is under way,
// since its commits are about to become a live project's.
func guarded(rec Record) bool {
	return rec.Live() || rec.Adoption != nil && rec.Graduated == nil
}

// wentLive reports whether rec went live with adopt finish, as opposed
// to a project whose adoption is under way, or the copy of one about to
// go live, whose base branch must be recorded rather than guessed.
func wentLive(rec Record) bool {
	return rec.Live() && rec.Adoption != nil && rec.Adoption.Commit != ""
}

// sharedBranches are the branches every team shares, whatever the process
// standard says: production and integration branches and release
// branches.
var sharedBranches = []string{"main", "master", "develop", "development", "release/*", "release"}

// sharedBranch says why branch, which is not the base, is a shared branch
// that takes merged work only, "" when it is not: one of sharedBranches,
// or a long-lived branch the process values name. branch.protection and
// branch.model name one by its exact name, such as staging; only
// branch.protection and release.branch-pattern give globs, such as
// hotfix/*, and release.branch-pattern patterns, such as
// release/<version>. branch.model often describes the work branches too,
// so it gives no glob, and a branch that branch.pattern names is work,
// never shared, whatever the values say.
func sharedBranch(branch string, values map[string]string) string {
	for _, p := range sharedBranches {
		if ok, _ := path.Match(p, branch); ok {
			return "every team shares " + p
		}
	}
	if p := BranchPattern(values); p != "" && regexp.MustCompile("^"+patternRegexp(p)+"$").MatchString(branch) {
		return ""
	}
	for _, key := range []string{"branch.protection", "branch.model", "release.branch-pattern"} {
		for _, word := range branchWords(values[key], key == "release.branch-pattern") {
			switch {
			case word == branch:
				return "named by " + key
			case strings.Contains(word, "*") && key != "branch.model":
				if ok, _ := path.Match(word, branch); ok {
					return "named by " + key + " as " + word
				}
			}
		}
	}
	return ""
}

// releaseBranch reports whether branch is a release branch: release/*
// or one release.branch-pattern names.
func releaseBranch(branch string, values map[string]string) bool {
	if ok, _ := path.Match("release/*", branch); ok || branch == "release" {
		return true
	}
	for _, word := range branchWords(values["release.branch-pattern"], true) {
		if ok, _ := path.Match(word, branch); ok {
			return true
		}
	}
	return false
}

// branchWords are the words of a process value that may name a branch:
// runs of branch name characters with trailing punctuation cut. A word
// that holds a <placeholder> is a pattern: made a * glob when patterns
// is set, else left out, since it names work branches as often as not.
func branchWords(v string, patterns bool) []string {
	var out []string
	for _, w := range strings.FieldsFunc(v, func(r rune) bool {
		return r != '/' && r != '*' && r != '-' && r != '_' && r != '.' && r != '<' && r != '>' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if placeholder.MatchString(w) {
			if !patterns {
				continue
			}
			w = placeholder.ReplaceAllString(w, "*")
		}
		if w = strings.Trim(w, "./-<>"); w != "" && w != "*" && !strings.ContainsAny(w, "<>") {
			out = append(out, w)
		}
	}
	return out
}

// placeholder is a <part> of a branch pattern, such as <version>.
var placeholder = regexp.MustCompile(`<[^<>\s]*>`)

// startPoint is the ref a branch for new work is cut from: the base as
// the remote holds it, origin/<base>, when that ref exists, else "" for
// the checkout's HEAD.
func startPoint(ctx context.Context, root, base string) string {
	remote := baseRemote(ctx, root, base)
	if _, err := git(ctx, root, "rev-parse", "--verify", "--quiet", "refs/remotes/"+remote+"/"+base+"^{commit}"); err == nil {
		return remote + "/" + base
	}
	return ""
}

// branchHint is what a refusal on the base branch suggests naming the new
// branch after: the ticket of the work, when the kit knows it, and a slug
// for what the commit does. Records marks a commit of the kit's records
// only, which no ticket of its own names.
type branchHint struct {
	ticket, slug string
	records      bool
	// from is the ref the branch is cut from, "" for HEAD.
	from string
	// release marks the release notes, which a release branch takes.
	release bool
}

// command is the command that creates the branch h suggests: the
// recorded branch.pattern filled with h's ticket and slug, else the ticket
// and the slug alone, with a note on the ticket key to fill in, whose
// placeholder git refuses.
func (h branchHint) command(root string, values map[string]string) string {
	slug := firstOf(h.slug, "<what-it-does>")
	name := slug
	if h.ticket != "" {
		name = h.ticket + "-" + slug
	}
	needsTicket := false
	if pattern := BranchPattern(values); pattern != "" {
		name, needsTicket = SuggestBranch(pattern, h.ticket, slug)
	}
	if loc := ticketToken.FindStringIndex(name); needsTicket && loc != nil {
		// A placeholder with a space, which git refuses, so the command
		// cannot be run as printed.
		tok := name[loc[0]:loc[1]]
		fill := "<ticket key>"
		if prefix, _, ok := strings.Cut(tok, "-<"); ok && tok[0] != '<' {
			fill = prefix + "-<ticket number>"
		}
		name = name[:loc[0]] + fill + name[loc[1]:]
	}
	cmd := fmt.Sprintf("git -C %s switch -c %s", shellCommand([]string{root}), shellCommand([]string{name}))
	if h.from != "" {
		// --no-track: the new branch must not push to the base.
		cmd = fmt.Sprintf("git -C %s switch --no-track -c %s %s", shellCommand([]string{root}), shellCommand([]string{name}), shellCommand([]string{h.from}))
	}
	switch {
	case needsTicket && h.records:
		cmd += " (as branch.pattern names branches: this commit holds the kit's records only, so put in the ticket of the release or of a chore ticket the team uses for such commits)"
	case needsTicket:
		cmd += " (as branch.pattern names branches, with the ticket of this work)"
	case strings.TrimSpace(values["branch.pattern"]) != "" && BranchPattern(values) == "":
		cmd += " (or a name as the branch.pattern in " + ProcessPath + " says)"
	}
	return cmd
}

// BranchCommand is the command that creates a branch for the work of
// ticket, named after slug as the branch.pattern committed in root says.
func BranchCommand(ctx context.Context, root, ticket, slug string) string {
	values, _ := CommittedProcess(ctx, root)
	return branchHint{ticket: ticket, slug: slug}.command(root, values)
}

// HeadBranch is the branch the checkout at root is on, "" on a detached
// HEAD or when git cannot tell.
func HeadBranch(ctx context.Context, root string) string {
	b, _ := git(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	return b
}

// liveSubject opens a refusal of checkLiveBaseWith: rec is a live project,
// or one adopt finish is about to make live, whose copy carries the mode
// but no adoption commit yet.
func liveSubject(rec Record) string {
	if rec.Adoption == nil || rec.Adoption.Commit == "" {
		return rec.Name + " is going live"
	}
	return rec.Name + " is a live project"
}

// checkLiveOldBase refuses a process set on live project rec while the
// main checkout is on the base branch the committed values give, so
// recording another branch.base does not commit onto the branch the kit
// protects now. A committed base the kit cannot tell or use is skipped,
// so that a broken one can be put right.
func checkLiveOldBase(ctx context.Context, root string, rec Record, committed map[string]string, hint ...branchHint) error {
	if !guarded(rec) {
		return nil
	}
	if _, err := liveBase(ctx, root, rec.Name, committed); err != nil || !wentLive(rec) && strings.TrimSpace(committed[baseBranchKey]) == "" {
		return nil
	}
	return checkLiveBaseWith(ctx, root, rec, committed, hint...)
}

// RecordsCommitRoute says when a change to the record of project name
// reaches its repository: with the next gate outcome or milestone, or, for
// a live project, which has neither, with the next request sync or release
// notes, or when adopt finish runs again.
func RecordsCommitRoute(s *state.Store, name string) string {
	if rec, err := Load(s, name); err == nil && rec.Live() {
		return liveCommitRoute(name)
	}
	return "committed with the next gate outcome or milestone"
}

func liveCommitRoute(name string) string {
	return fmt.Sprintf("committed when you run hrk project request sync --project %s on a branch other than the base", name)
}

// AdoptFinished is what AdoptFinish recorded.
type AdoptFinished struct {
	// Commit is the commit the adoption builds on: the merge base of HEAD
	// with the base as the remote holds it, which stays in the base's
	// history however the adoption's branch is merged, else HEAD when
	// there is none; Snapshot is the commit of the rendered records, ""
	// when they were already up to date.
	Commit, Snapshot string
	At               time.Time
	// Retried is set when the project was live already and finish only
	// committed its records. Updated is also set when the snapshot at HEAD
	// was live already, so that commit took in later record changes, the
	// Pending ones, rather than an adoption a failed commit left out.
	Retried, Updated bool
	Pending          int
	// Planned lists the milestones still planned: they stay in the record
	// and are not run.
	Planned []string
	// Checks are the repository's own checks finish compared between the
	// base and HEAD; Fresh is the base it read after fetching.
	Checks []CheckRun
	Fresh  Freshness
	// Bases says which front matter finish moved to the merge base, and
	// BasesCommit is the commit that holds the move.
	Bases       []string
	BasesCommit string
}

// AdoptFinishOptions are the user's choices for adopt finish: AllowStale goes
// on after a failed fetch; RunChecks lets finish run the repository's own
// checks the audit listed, and SkipChecks goes live without them.
type AdoptFinishOptions struct {
	AllowStale, RunChecks, SkipChecks bool
	// UpdateBases moves adopted-at and built-on to the merge base when
	// they name an older commit of the base, as after a sync merge, and
	// the files they cite did not change since.
	UpdateBases bool
}

// checksConsentError asks the user to let finish run checks, commands an
// audit runner wrote, in the checkout at root with the user's environment.
func checksConsentError(root, name string, checks []AuditCheck) error {
	cmds := make([]string, len(checks))
	for i, c := range checks {
		cmds[i] = "`" + c.Command + "`"
	}
	return fmt.Errorf("finish compares the repository's own checks the audit listed, running each in %s with your environment: %s; read them, then run hrk project adopt finish %s --run-checks, or --skip-checks to go live without comparing them",
		root, strings.Join(cmds, ", "), name)
}

// AdoptFinish turns registered project name into a live project: it
// records the mode and the commit and time of the adoption, then commits
// the rendered records, at a commit point like a gate outcome. It refuses
// while the latest adoption audit's gaps are not imported or a gap is
// undecided; while the process standard, read as a live project reads it,
// misses a required item; while HEAD holds no adoption baseline; while a
// milestone is in progress, or a runner of a stage
// project run refuses on a live project has not ended; and while the main
// checkout is busy, on the base branch or on a detached HEAD. Planned
// milestones stay in the record and are not run.
//
// When the project is live already but its records are not committed,
// after a failed commit or a later record change, finish runs only the
// records commit.
func AdoptFinish(ctx context.Context, s *state.Store, name string, now time.Time, o AdoptFinishOptions) (AdoptFinished, error) {
	p, err := s.ProjectByName(name)
	if err != nil {
		return AdoptFinished{}, err
	}
	if p.Reserved {
		return AdoptFinished{}, fmt.Errorf("project %s is still being set up", name)
	}
	if err := checkRepository(ctx, p); err != nil {
		return AdoptFinished{}, err
	}
	rec, err := Load(s, name)
	if err != nil {
		return AdoptFinished{}, err
	}
	values, err := CommittedProcess(ctx, p.Path)
	if err != nil {
		values = map[string]string{} // RequireProcess and the base check say why
	}
	fresh := Refresh(ctx, p.Path, values)
	for _, w := range fresh.Warnings(p.Path, now) {
		fmt.Fprintln(noKeyOut, w)
	}
	if err := fresh.Refusal(p.Path, o.AllowStale, now); err != nil {
		return AdoptFinished{}, err
	}
	if o.RunChecks && o.SkipChecks {
		return AdoptFinished{}, errors.New("--run-checks and --skip-checks exclude each other; give one")
	}
	if rec.Live() {
		return recommitAdoption(ctx, s, p, rec)
	}
	if rec.Graduated != nil {
		return AdoptFinished{}, fmt.Errorf("%s graduated on %s and left the kit's lifecycle", name, day(rec.Graduated.At))
	}
	planned := plannedMilestones(rec)
	if m := RunningMilestone(rec); m != nil {
		return AdoptFinished{}, fmt.Errorf("milestone %s of %s is in progress; finish it (hrk project milestone done %s) before the project goes live; a live project runs no milestone, and planned ones stay in the record without being run",
			m.ID, name, m.ID)
	}
	tasks, err := s.List()
	if err != nil {
		return AdoptFinished{}, err
	}
	for _, t := range tasks {
		if t.Project == name && LiveRefusedStage(t.Stage) && !t.Status.Terminal() {
			return AdoptFinished{}, fmt.Errorf("runner %s (stage %s) of %s is %s, and a live project runs no %s stage: wait for it or stop it (hrk stop %s), then retry",
				t.ID, t.Stage, name, t.Status, t.Stage, t.ID)
		}
	}
	if err := gapsFinishError(rec, tasks); err != nil {
		return AdoptFinished{}, err
	}
	head, err := git(ctx, p.Path, "rev-parse", "--verify", "-q", "HEAD")
	if err != nil || head == "" {
		return AdoptFinished{}, fmt.Errorf("%s has no commit yet; a live project is adopted at a commit", p.Path)
	}
	live := rec // the checklist and the base branch as the live project reads them
	live.Mode = ModeLive
	if err := RequireProcess(ctx, p.Path, live); err != nil {
		return AdoptFinished{}, err
	}
	// The adoption builds on the merge base with the base as the remote
	// holds it: a commit of the base, which no squash merge orphans.
	mergeBase := fresh.MergeBase(ctx, p.Path)
	// With UpdateBases, a baseline and a description on an older commit of
	// the base are moved below, once the checkout is known to be fit.
	want := mergeBase
	if o.UpdateBases {
		want = ""
	}
	if err := baselineError(ctx, p.Path, rec, want, fresh.Ref); err != nil {
		return AdoptFinished{}, err
	}
	if err := builtOnError(ctx, p.Path, name, want, fresh.Ref); err != nil {
		return AdoptFinished{}, err
	}
	if wrong, err := PathMismatches(ctx, p.Path, values, rec); err != nil {
		return AdoptFinished{}, err
	} else if len(wrong) > 0 {
		return AdoptFinished{}, fmt.Errorf("the process standard names paths HEAD does not hold: %s; correct them on this branch: hrk project process set --project %s <key>=<value>, then retry",
			strings.Join(wrong, "; "), name)
	}
	// Refuse early, under no lock, so the mode is not left recorded but
	// uncommitted; the commit checks again under the checkout lock, and a
	// retry commits what a failed commit left.
	if err := checkCheckout(ctx, s, p); err != nil {
		return AdoptFinished{}, err
	}
	if err := checkLiveBase(ctx, p.Path, live, branchHint{slug: "adopt-delivery-process"}); err != nil {
		return AdoptFinished{}, err
	}
	var bases []string
	var basesCommit string
	if o.UpdateBases && mergeBase != "" {
		if bases, basesCommit, err = moveBases(ctx, p.Path, mergeBase); err != nil {
			return AdoptFinished{}, err
		}
		if err := baselineError(ctx, p.Path, rec, mergeBase, fresh.Ref); err != nil {
			return AdoptFinished{}, err
		}
		if err := builtOnError(ctx, p.Path, name, mergeBase, fresh.Ref); err != nil {
			return AdoptFinished{}, err
		}
	}
	var runs []CheckRun
	switch checks := RunnableChecks(rec); {
	case len(checks) == 0 || o.SkipChecks:
	case !o.RunChecks:
		return AdoptFinished{}, checksConsentError(p.Path, name, checks)
	default:
		if runs, err = compareChecks(ctx, noKeyOut, p.Path, mergeBase, checks); err != nil {
			return AdoptFinished{}, err
		}
		if err := checksError(runs, mergeBase, fresh.Ref); err != nil {
			return AdoptFinished{}, err
		}
	}
	adoptedAt := firstOf(mergeBase, head)
	at := stamp(now)
	if _, err := Update(s, name, func(r *Record) error {
		if r.Live() {
			return fmt.Errorf("%s is already a live project", name)
		}
		if err := undecidedError(*r); err != nil {
			return err
		}
		a := Adoption{}
		if r.Adoption != nil {
			a = *r.Adoption // the audit's gaps and their decisions stay
		}
		a.Commit, a.At = adoptedAt, at
		r.Mode, r.Adoption = ModeLive, &a
		text := fmt.Sprintf("%s at %s%s", stepFinish, shortSHA(adoptedAt), baseMark(fresh))
		switch {
		case o.SkipChecks && len(RunnableChecks(*r)) > 0:
			text += "; the repository's own checks were not compared"
		case len(runs) > 0:
			text += fmt.Sprintf("; compared %d of the repository's own check(s)", len(runs))
		}
		if len(planned) > 0 {
			text += fmt.Sprintf("; planned milestones %s stay in the record and are not run", strings.Join(planned, ", "))
		}
		r.Decisions = append(r.Decisions, Decision{At: at, Text: text})
		return nil
	}); err != nil {
		return AdoptFinished{}, err
	}
	done := AdoptFinished{Commit: adoptedAt, At: at, Planned: planned, Checks: runs, Fresh: fresh, Bases: bases, BasesCommit: basesCommit}
	done.Snapshot, err = Commit(ctx, s, name, liveMessage(ctx, p.Path, "docs(project): adopt as a live project"))
	if err != nil {
		return done, fmt.Errorf("%s is live in the kit's record, but its records are not committed: %w\nonce the cause is fixed, run hrk project adopt finish %s again to commit them", name, err, name)
	}
	return done, nil
}

// recommitAdoption commits the records of live project rec when the last
// commit left them out: no commit holds the adoption, after a failed
// adoption commit, or record changes made since are pending. This
// run is a live project's records commit point, since it has no gate
// outcome or milestone. With nothing to commit finish refuses.
func recommitAdoption(ctx context.Context, s *state.Store, p state.Project, rec Record) (AdoptFinished, error) {
	snap, ok, err := committedSnapshot(ctx, p.Path)
	if err != nil {
		return AdoptFinished{}, err
	}
	adopted, err := adoptionCommitted(ctx, p.Path, rec.Adoption.Commit)
	if err != nil {
		return AdoptFinished{}, err
	}
	if rec.Pending == 0 && (adopted || ok && snap.Live()) {
		return AdoptFinished{}, fmt.Errorf("%s is already a live project, adopted at %s on %s", p.Name, shortSHA(rec.Adoption.Commit), day(rec.Adoption.At))
	}
	// Once a commit on any branch holds the adoption, what is left is the
	// record changes made since, even on a branch cut before that commit.
	done := AdoptFinished{
		Commit: rec.Adoption.Commit, At: rec.Adoption.At, Retried: true, Updated: adopted,
		Pending: rec.Pending, Planned: plannedMilestones(rec),
	}
	if err := checkCheckout(ctx, s, p); err != nil {
		return done, err
	}
	if err := checkLiveBase(ctx, p.Path, rec, branchHint{slug: "records", records: true}); err != nil {
		return done, err
	}
	msg := "docs(project): adopt as a live project"
	if done.Updated {
		msg = "docs(project): update records"
	}
	done.Snapshot, err = Commit(ctx, s, p.Name, liveMessage(ctx, p.Path, msg))
	return done, err
}

// AdoptionOrphan says that the adoption commit of live project rec is in
// no history of HEAD of root, as after a squash merge of the branch an
// older kit recorded it on, so git gc may drop it; "" when HEAD holds it
// or the project is not live. The adoption baseline's adopted-at, a commit
// of the base, is named as the lasting one when HEAD holds it.
func AdoptionOrphan(ctx context.Context, root string, rec Record) string {
	if !rec.Live() || rec.Adoption.Commit == "" {
		return ""
	}
	if _, err := git(ctx, root, "merge-base", "--is-ancestor", rec.Adoption.Commit, "HEAD"); err == nil {
		return ""
	}
	line := fmt.Sprintf("the adoption commit %s is not in the history of HEAD, as after a squash merge of the adoption's branch, so git gc may drop it", shortSHA(rec.Adoption.Commit))
	if data, ok, err := committedFile(ctx, root, AdoptionPath); err == nil && ok {
		var meta struct {
			AdoptedAt string `yaml:"adopted-at"`
		}
		if front, _, err := splitFrontMatter(data); err == nil && yaml.Unmarshal(front, &meta) == nil && commitSHA.MatchString(strings.TrimSpace(meta.AdoptedAt)) {
			line += fmt.Sprintf("; %s names adopted-at %s, a commit of the base, which stays", AdoptionPath, strings.TrimSpace(meta.AdoptedAt))
		}
	}
	return line
}

// adoptionCommitted reports whether a commit on any ref of root added a
// project.md snapshot holding the adoption commit sha, that is, whether
// the adoption's records commit was made.
func adoptionCommitted(ctx context.Context, root, sha string) (bool, error) {
	out, err := git(ctx, root, "log", "--all", "-1", "--format=%H", "-S"+sha, "--", SnapshotPath)
	if err != nil {
		return false, fmt.Errorf("look for the adoption commit in %s: %w", root, err)
	}
	return strings.TrimSpace(out) != "", nil
}

// checkRepository refuses a project whose folder is gone or is not a git
// repository any more.
func checkRepository(ctx context.Context, p state.Project) error {
	if _, err := os.Stat(p.Path); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the folder %s of %s is gone; move it back, or drop the project with: hrk project forget %s", p.Path, p.Name, p.Name)
	} else if err != nil {
		return err
	}
	if _, err := git(ctx, p.Path, "rev-parse", "--git-dir"); err != nil {
		return fmt.Errorf("%s of %s is not a git repository", p.Path, p.Name)
	}
	return nil
}

// plannedMilestones lists the ids of rec's planned milestones.
func plannedMilestones(rec Record) []string {
	var ids []string
	for _, m := range rec.Milestones {
		if m.Status == MilestonePlanned {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
