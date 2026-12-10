package project

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/state"
)

// DiscoveryStages are the stages that discover a project from its brief,
// up to the approval pack. A live project runs none of them.
var DiscoveryStages = []string{"intake", "spec", "ux", "design", "architecture", "roadmap", GatePack}

// IsDiscoveryStage reports whether stage is one of DiscoveryStages.
func IsDiscoveryStage(stage string) bool { return slices.Contains(DiscoveryStages, stage) }

// LiveRefusedStage reports whether project run refuses stage on a live
// project: a discovery stage, the change request stage or graduation.
func LiveRefusedStage(stage string) bool {
	return IsDiscoveryStage(stage) || stage == "change" || stage == GraduateStage
}

// baseBranchKey is the process value naming the branch merged work lands
// on, which a live project never commits to directly.
const baseBranchKey = "branch.base"

// spawnHint is the command a live project's work goes through until
// requests arrive.
func spawnHint(name string) string {
	return fmt.Sprintf("hrk spawn --project %s --stdin", name)
}

// refuseLive refuses what, a step of the lifecycle of a project discovered
// from a brief, on a live project. A live project runs no gate outcome,
// milestone or graduation in this version: large work goes to initiatives
// in a later release.
func refuseLive(rec Record, what string) error {
	if !rec.Live() {
		return nil
	}
	return fmt.Errorf("%s is a live project: %s does not apply to it, since a live project has no spec, pack, milestones or graduation; large work on live projects arrives in a later release; until then spawn the work directly, naming its ticket: %s",
		rec.Name, what, spawnHint(rec.Name))
}

// liveStageError refuses a stage that project run starts on a live
// project: the discovery stages, which a live repository's docs stand in
// for, the change request stage and graduation, which build on them.
func liveStageError(rec Record, s Stage) error {
	if !rec.Live() || s.Milestone {
		return nil
	}
	if s.Name == "change" {
		return fmt.Errorf("%s is a live project, so it takes no change request against an approved scope; requests on live projects (hrk project request) arrive in a later release; until then spawn the work directly, naming its ticket: %s",
			rec.Name, spawnHint(rec.Name))
	}
	return fmt.Errorf("%s is a live project: it was adopted with its repository's docs in place of a spec and pack, so stage %s does not run; requests on live projects (hrk project request) arrive in a later release; until then spawn the work directly, naming its ticket: %s",
		rec.Name, s.Name, spawnHint(rec.Name))
}

// validBaseBranch reports whether v is a local branch name git accepts,
// without a remote or refs/ prefix, made of letters, digits and . _ / -.
func validBaseBranch(v string) bool {
	if v == "" || v == "@" || v == "HEAD" || strings.HasPrefix(v, "-") || strings.HasSuffix(v, ".") ||
		strings.Contains(v, "..") || strings.Contains(v, "@{") ||
		strings.HasPrefix(v, "refs/") || strings.HasPrefix(v, "origin/") || strings.HasPrefix(v, "remotes/") {
		return false
	}
	if strings.ContainsFunc(v, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("._/-", r)
	}) {
		return false
	}
	for part := range strings.SplitSeq(v, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// LiveBase returns the branch a live project's merged work lands on: the
// process value branch.base of the standard committed at HEAD of root
// when it records one, else the branch origin's HEAD names, else "" when
// neither says.
func LiveBase(ctx context.Context, root string) (string, error) {
	values, err := CommittedProcess(ctx, root)
	if err != nil {
		return "", fmt.Errorf("read %s for %s: %w", ProcessPath, baseBranchKey, err)
	}
	return liveBase(ctx, root, values)
}

// liveBase is LiveBase from the process values given. A branch.base that
// is not a local branch name, or names no local branch, is an error: the
// base is then unknown, and the caller refuses rather than commit
// unprotected.
func liveBase(ctx context.Context, root string, values map[string]string) (string, error) {
	if b := strings.TrimSpace(values[baseBranchKey]); b != "" {
		if !validBaseBranch(b) {
			return "", fmt.Errorf("%s is not a local branch name, such as main (no origin/, remotes/ or refs/ prefix, no spaces or quotes)", baseBranchKey)
		}
		if _, err := git(ctx, root, "rev-parse", "--verify", "--quiet", "refs/heads/"+b); err != nil {
			return "", fmt.Errorf("%s names %s, which is not a local branch of %s", baseBranchKey, b, root)
		}
		return b, nil
	}
	if ref, err := git(ctx, root, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if b, ok := strings.CutPrefix(ref, "origin/"); ok && b != "" {
			return b, nil
		}
	}
	return "", nil
}

// checkLiveBase refuses a commit into the main checkout of a live project
// while it is on the base branch, which takes merged work only, or on a
// detached HEAD, where the commit would land on no branch, and says how to
// create a branch for the commit. It also refuses while the base branch
// cannot be told from branch.base. A project that is not live, and a
// repository with neither branch.base nor origin/HEAD, pass.
func checkLiveBase(ctx context.Context, root string, rec Record) error {
	if !rec.Live() {
		return nil
	}
	values, err := CommittedProcess(ctx, root)
	if err != nil {
		return fmt.Errorf("%s is a live project and the kit cannot read %s for %s, so it does not know the base branch it must not commit to: %w",
			rec.Name, ProcessPath, baseBranchKey, err)
	}
	return checkLiveBaseWith(ctx, root, rec, values)
}

// checkLiveBaseWith is checkLiveBase with the process values given, such
// as the ones process set is about to record.
func checkLiveBaseWith(ctx context.Context, root string, rec Record, values map[string]string) error {
	if !rec.Live() {
		return nil
	}
	branchCmd := fmt.Sprintf("git -C %s switch -c <branch>", shellCommand([]string{root}))
	if pattern := strings.TrimSpace(values["branch.pattern"]); pattern != "" {
		branchCmd += fmt.Sprintf(" (named as branch.pattern says: %s)", oneLine(pattern))
	}
	head, err := git(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil || head == "" {
		return fmt.Errorf("%s is a live project and its main checkout %s is on a detached HEAD, where a commit lands on no branch; create a branch for this commit first: %s, then retry",
			rec.Name, root, branchCmd)
	}
	base, err := liveBase(ctx, root, values)
	if err != nil {
		return fmt.Errorf("%s is a live project and the kit does not know the base branch it must not commit to: %w; record the right one on a branch other than the base: hrk project process set --project %s %s=<branch>",
			rec.Name, err, rec.Name, baseBranchKey)
	}
	if base == "" || head != base {
		return nil
	}
	return fmt.Errorf("%s is a live project and its main checkout %s is on the base branch %s, which takes merged work only; create a branch for this commit first: %s, then retry",
		rec.Name, root, base, branchCmd)
}

// AdoptFinished is what AdoptFinish recorded.
type AdoptFinished struct {
	// Commit is HEAD of the main checkout the adoption was recorded at;
	// Snapshot is the commit of the rendered records, "" when they were
	// already up to date.
	Commit, Snapshot string
	At               time.Time
	// Retried is set when the project was live already and finish only
	// committed the records an earlier finish left uncommitted.
	Retried bool
	// Planned lists the milestones still planned: they stay in the record
	// and are not run.
	Planned []string
}

// AdoptFinish turns registered project name into a live project: it
// records the mode and the commit and time of the adoption, then commits
// the rendered records, at a commit point like a gate outcome. It refuses
// while the process standard, read as a live project reads it, misses a
// required item; while a milestone is in progress, or a runner of a stage
// project run refuses on a live project has not ended; and while the main
// checkout is busy, on the base branch or on a detached HEAD. Planned
// milestones stay in the record and are not run.
//
// When the project is live already but its records are not committed,
// such as after a failed commit, finish runs only the records commit.
func AdoptFinish(ctx context.Context, s *state.Store, name string, now time.Time) (AdoptFinished, error) {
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
	head, err := git(ctx, p.Path, "rev-parse", "--verify", "-q", "HEAD")
	if err != nil || head == "" {
		return AdoptFinished{}, fmt.Errorf("%s has no commit yet; a live project is adopted at a commit", p.Path)
	}
	live := rec // the checklist and the base branch as the live project reads them
	live.Mode = ModeLive
	if err := RequireProcess(ctx, p.Path, live); err != nil {
		return AdoptFinished{}, err
	}
	// Refuse early, under no lock, so the mode is not left recorded but
	// uncommitted; the commit checks again under the checkout lock, and a
	// retry commits what a failed commit left.
	if err := checkCheckout(ctx, s, p); err != nil {
		return AdoptFinished{}, err
	}
	if err := checkLiveBase(ctx, p.Path, live); err != nil {
		return AdoptFinished{}, err
	}
	at := stamp(now)
	if _, err := Update(s, name, func(r *Record) error {
		if r.Live() {
			return fmt.Errorf("%s is already a live project", name)
		}
		r.Mode, r.Adoption = ModeLive, &Adoption{Commit: head, At: at}
		text := fmt.Sprintf("adopted as a live project at %s (hrk project adopt finish)", shortSHA(head))
		if len(planned) > 0 {
			text += fmt.Sprintf("; planned milestones %s stay in the record and are not run", strings.Join(planned, ", "))
		}
		r.Decisions = append(r.Decisions, Decision{At: at, Text: text})
		return nil
	}); err != nil {
		return AdoptFinished{}, err
	}
	done := AdoptFinished{Commit: head, At: at, Planned: planned}
	done.Snapshot, err = Commit(ctx, s, name, ticketMessage(ctx, p.Path, "", "docs(project): adopt as a live project"))
	if err != nil {
		return done, fmt.Errorf("%s is live in the kit's record, but its records are not committed: %w\nonce the cause is fixed, run hrk project adopt finish %s again to commit them", name, err, name)
	}
	return done, nil
}

// recommitAdoption commits the records of live project rec again when the
// last commit left them out: changes are pending, or the snapshot at HEAD
// is not live. Else the adoption is done and finish refuses.
func recommitAdoption(ctx context.Context, s *state.Store, p state.Project, rec Record) (AdoptFinished, error) {
	snap, ok, err := committedSnapshot(ctx, p.Path)
	if err != nil {
		return AdoptFinished{}, err
	}
	if rec.Pending == 0 && ok && snap.Live() {
		return AdoptFinished{}, fmt.Errorf("%s is already a live project, adopted at %s on %s", p.Name, shortSHA(rec.Adoption.Commit), day(rec.Adoption.At))
	}
	done := AdoptFinished{Commit: rec.Adoption.Commit, At: rec.Adoption.At, Retried: true, Planned: plannedMilestones(rec)}
	if err := checkCheckout(ctx, s, p); err != nil {
		return done, err
	}
	if err := checkLiveBase(ctx, p.Path, rec); err != nil {
		return done, err
	}
	done.Snapshot, err = Commit(ctx, s, p.Name, ticketMessage(ctx, p.Path, "", "docs(project): adopt as a live project"))
	return done, err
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
