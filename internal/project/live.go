package project

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

// DiscoveryStages are the stages that discover a project from its brief,
// up to the approval pack. A live project runs none of them.
var DiscoveryStages = []string{"intake", "spec", "ux", "design", "architecture", "roadmap", GatePack}

// IsDiscoveryStage reports whether stage is one of DiscoveryStages.
func IsDiscoveryStage(stage string) bool { return slices.Contains(DiscoveryStages, stage) }

// baseBranchKey is the process value naming the branch merged work lands
// on, which a live project never commits to directly.
const baseBranchKey = "branch.base"

// liveStageError refuses a stage that project run starts on a live
// project: the discovery stages, which a live repository's docs stand in
// for, the change request stage and graduation, which build on them.
func liveStageError(rec Record, s Stage) error {
	if !rec.Live() || s.Milestone {
		return nil
	}
	spawn := fmt.Sprintf("hrk spawn --project %s --stdin", rec.Name)
	if s.Name == "change" {
		return fmt.Errorf("%s is a live project, so it takes no change request against an approved scope; requests on live projects (hrk project request) arrive in a later release; until then spawn the work directly, naming its ticket: %s",
			rec.Name, spawn)
	}
	return fmt.Errorf("%s is a live project: it was adopted with its repository's docs in place of a spec and pack, so stage %s does not run; requests on live projects (hrk project request) arrive in a later release; until then spawn the work directly, naming its ticket: %s",
		rec.Name, s.Name, spawn)
}

// LiveBase returns the branch a live project's merged work lands on: the
// process value branch.base when the committed standard records one, else
// the branch origin's HEAD names, else "" when neither says.
func LiveBase(ctx context.Context, root string) (string, error) {
	values, err := CommittedProcess(ctx, root)
	if err != nil {
		return "", err
	}
	if b := strings.TrimSpace(values[baseBranchKey]); b != "" {
		return strings.TrimPrefix(firstWord(b), "origin/"), nil
	}
	if ref, err := git(ctx, root, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if b, ok := strings.CutPrefix(ref, "origin/"); ok && b != "" {
			return b, nil
		}
	}
	return "", nil
}

// checkLiveBase refuses a commit into the main checkout of a live project
// while it is on the base branch, which takes merged work only, and says
// how to create a branch for the commit. A project that is not live, a
// detached HEAD and a repository whose base branch is not known pass.
func checkLiveBase(ctx context.Context, root string, rec Record) error {
	if !rec.Live() {
		return nil
	}
	base, err := LiveBase(ctx, root)
	if err != nil {
		return fmt.Errorf("read the base branch: %w", err)
	}
	head, herr := git(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	if base == "" || herr != nil || head != base {
		return nil
	}
	hint := ""
	if values, err := CommittedProcess(ctx, root); err == nil {
		if pattern := strings.TrimSpace(values["branch.pattern"]); pattern != "" {
			hint = fmt.Sprintf(" (named as branch.pattern says: %s)", oneLine(pattern))
		}
	}
	return fmt.Errorf("%s is a live project and its main checkout %s is on the base branch %s, which takes merged work only; create a branch for this commit first: git -C %s switch -c <branch>%s, then retry",
		rec.Name, root, base, shellCommand([]string{root}), hint)
}

// AdoptFinished is what AdoptFinish recorded.
type AdoptFinished struct {
	// Commit is HEAD of the main checkout the adoption was recorded at;
	// Snapshot is the commit of the rendered records, "" when they were
	// already up to date.
	Commit, Snapshot string
	At               time.Time
}

// AdoptFinish turns registered project name into a live project: it
// records the mode and the commit and time of the adoption, then commits
// the rendered records, at a commit point like a gate outcome. It refuses
// while the process standard, read as a live project reads it, misses a
// required item; while a milestone is in progress or a discovery runner is
// live, which a live project would leave orphaned; and while the main
// checkout is on the base branch or busy.
func AdoptFinish(ctx context.Context, s *state.Store, name string, now time.Time) (AdoptFinished, error) {
	p, err := s.ProjectByName(name)
	if err != nil {
		return AdoptFinished{}, err
	}
	if p.Reserved {
		return AdoptFinished{}, fmt.Errorf("project %s is still being set up", name)
	}
	rec, err := Load(s, name)
	if err != nil {
		return AdoptFinished{}, err
	}
	if rec.Live() {
		return AdoptFinished{}, fmt.Errorf("%s is already a live project, adopted at %s on %s", name, shortSHA(rec.Adoption.Commit), day(rec.Adoption.At))
	}
	if rec.Graduated != nil {
		return AdoptFinished{}, fmt.Errorf("%s graduated on %s and left the kit's lifecycle", name, day(rec.Graduated.At))
	}
	if m := RunningMilestone(rec); m != nil {
		return AdoptFinished{}, fmt.Errorf("milestone %s of %s is in progress; finish it (hrk project milestone done %s) before the project goes live", m.ID, name, m.ID)
	}
	tasks, err := s.List()
	if err != nil {
		return AdoptFinished{}, err
	}
	if t := liveDiscoveryRunner(tasks, name); t != nil {
		return AdoptFinished{}, fmt.Errorf("discovery runner %s (stage %s) of %s is %s; a live project runs no discovery: wait for it or stop it (hrk stop %s), then retry",
			t.ID, t.Stage, name, t.Status, t.ID)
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
	// uncommitted; the commit checks again under the checkout lock.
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
		// Again under the record lock, for a runner started meanwhile.
		tasks, err := s.List()
		if err != nil {
			return err
		}
		if t := liveDiscoveryRunner(tasks, name); t != nil {
			return fmt.Errorf("discovery runner %s (stage %s) of %s started meanwhile; wait for it or stop it (hrk stop %s), then retry", t.ID, t.Stage, name, t.ID)
		}
		if r.Adoption == nil {
			r.Adoption = &Adoption{}
		}
		r.Mode, r.Adoption.Commit, r.Adoption.At = ModeLive, head, at
		r.Decisions = append(r.Decisions, Decision{At: at, Text: fmt.Sprintf("adopted as a live project at %s (hrk project adopt finish)", shortSHA(head))})
		return nil
	}); err != nil {
		return AdoptFinished{}, err
	}
	done := AdoptFinished{Commit: head, At: at}
	done.Snapshot, err = Commit(ctx, s, name, ticketMessage(ctx, p.Path, "", "docs(project): adopt as a live project"))
	if err != nil {
		return done, fmt.Errorf("%s is live in the kit's record, but its records are not committed: %w", name, err)
	}
	return done, nil
}

// liveDiscoveryRunner returns a task of project name at a discovery stage
// that has not ended, or nil.
func liveDiscoveryRunner(tasks []*task.Task, name string) *task.Task {
	for _, t := range tasks {
		if t.Project == name && IsDiscoveryStage(t.Stage) && !t.Status.Terminal() {
			return t
		}
	}
	return nil
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
