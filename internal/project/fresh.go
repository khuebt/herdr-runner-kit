package project

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/state"
)

// FetchTimeout bounds the fetch each adoption step starts with.
var FetchTimeout = 90 * time.Second

// AllowStaleFlag lets an adoption step that writes or commits continue
// on the remote-tracking refs a failed fetch left as they were.
const AllowStaleFlag = "--allow-stale-refs"

// MovedALot is how many commits the base may move after a step of the
// adoption before the kit suggests running the audit or the as-built
// check again.
const MovedALot = 20

// Freshness is the base branch as the kit read it after bringing the
// remote-tracking refs up to date: every adoption step reads the
// repository at Commit, the base as the remote holds it.
type Freshness struct {
	// Remote is the remote fetched: the one branch.<base>.remote names,
	// else origin; "" when the repository has no such remote, so the kit
	// reads the local branches as they are.
	Remote string `json:"remote,omitempty"`
	// Base is the base branch, "" when the kit cannot tell it.
	Base string `json:"base,omitempty"`
	// Ref is what the kit reads the base at: <remote>/<base>, else the
	// local base; Commit is the commit it points at.
	Ref    string `json:"ref,omitempty"`
	Commit string `json:"commit,omitempty"`
	// Fetched is set when the fetch succeeded; FetchError says why it
	// failed, and LastFetch is when FETCH_HEAD was last written before
	// it, zero when never.
	Fetched    bool      `json:"fetched"`
	FetchError string    `json:"fetchError,omitempty"`
	LastFetch  time.Time `json:"lastFetch,omitzero"`
	// Behind counts the commits of Ref the local base branch lacks.
	Behind int `json:"behind,omitempty"`
	// Head is the commit of the checkout's HEAD.
	Head    string `json:"head,omitempty"`
	Shallow bool   `json:"shallow,omitempty"`
}

// Stale reports whether the fetch failed, so the refs may be out of date.
func (f Freshness) Stale() bool { return f.FetchError != "" }

// Line describes what the kit read the base at, on one line, such as
// "origin/main at 1a2b3c4d5e6f (fetched now)".
func (f Freshness) Line() string {
	if f.Ref == "" {
		return "unknown (no base branch to read)"
	}
	line := fmt.Sprintf("%s at %s", f.Ref, shortSHA(f.Commit))
	switch {
	case f.Remote == "":
		line += " (no remote: the local branch as it is)"
	case f.Stale():
		line += " (possibly stale: the fetch failed)"
	case f.Fetched:
		line += " (fetched now)"
	}
	return line
}

// Warnings are what the user must know about the refs the kit read: a
// failed fetch, with why and the age of the last good one, no remote, a
// local base behind its upstream, with the command that fast-forwards it,
// and a shallow clone.
func (f Freshness) Warnings(root string, now time.Time) []string {
	var out []string
	switch {
	case f.Stale():
		out = append(out, fmt.Sprintf("warning: could not fetch %s: %s; the remote-tracking refs and the facts read from them are possibly stale (last successful fetch: %s)",
			f.Remote, f.FetchError, fetchAge(f.LastFetch, now)))
	case f.Remote == "" && f.Base != "":
		out = append(out, fmt.Sprintf("note: %s has no remote to fetch, so the kit reads the local branch %s as it is", root, f.Base))
	}
	if f.Behind > 0 {
		out = append(out, fmt.Sprintf("warning: the local branch %s is %d commit(s) behind %s; the kit reads %s and never moves your branch: fast-forward it with %s",
			f.Base, f.Behind, f.Ref, f.Ref, fastForward(root, f)))
	}
	if f.Shallow {
		out = append(out, "note: shallow clone: merge bases and commit counts read only the fetched history")
	}
	return out
}

// Refusal is the error of a step that writes or commits while the fetch
// failed, nil when it did not or allow is set.
func (f Freshness) Refusal(root string, allow bool, now time.Time) error {
	if !f.Stale() || allow {
		return nil
	}
	return fmt.Errorf("could not fetch %s in %s (%s), so %s may be stale (last successful fetch: %s); retry once the remote is reachable, or pass %s to continue on the refs as they are",
		f.Remote, root, f.FetchError, orDash(f.Ref), fetchAge(f.LastFetch, now), AllowStaleFlag)
}

// fastForward is the command that fast-forwards the local base to f.Ref:
// a merge when the checkout is on it, else a fetch that refuses anything
// but a fast-forward.
func fastForward(root string, f Freshness) string {
	dir := shellCommand([]string{root})
	if f.Remote == "" {
		return fmt.Sprintf("git -C %s merge --ff-only %s", dir, shellCommand([]string{f.Ref}))
	}
	return fmt.Sprintf("git -C %s fetch %s %s (or, on that branch, git -C %s merge --ff-only %s)",
		dir, shellCommand([]string{f.Remote}), shellCommand([]string{f.Base + ":" + f.Base}), dir, shellCommand([]string{f.Ref}))
}

// fetchAge says how long ago t was, "never" when it is zero.
func fetchAge(t, now time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "under a minute ago"
	case d < time.Hour:
		return fmt.Sprintf("%d minute(s) ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hour(s) ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d day(s) ago", int(d.Hours()/24))
}

// Refresh brings the remote-tracking refs of root up to date and reads
// the base branch at them. It fetches the remote that holds base, with
// its tags, under FetchTimeout and without a prompt: a fetch changes no
// local branch, no checkout and no working tree, and Refresh never pulls,
// merges, rebases or prunes. A failed fetch is no error: Freshness says
// why, and the caller warns, or refuses when it writes. base "" is the
// base liveBase would guess from values.
func Refresh(ctx context.Context, root string, values map[string]string) Freshness {
	base := strings.TrimSpace(values[baseBranchKey])
	if base == "" {
		base, _ = liveBase(ctx, root, "", values)
	}
	f := Freshness{Base: base}
	if remote := baseRemote(ctx, root, base); hasRemote(ctx, root, remote) {
		f.Remote = remote
		f.LastFetch = fetchHeadTime(ctx, root)
		if err := fetch(ctx, root, remote); err != nil {
			f.FetchError = err.Error()
		} else {
			f.Fetched = true
		}
	}
	f.read(ctx, root)
	return f
}

// read fills the ref, commit, local lag, HEAD and shallowness of f from
// the refs of root as they are, without fetching.
func (f *Freshness) read(ctx context.Context, root string) {
	f.Head, _ = git(ctx, root, "rev-parse", "--verify", "-q", "HEAD^{commit}")
	if shallow, err := git(ctx, root, "rev-parse", "--is-shallow-repository"); err == nil && shallow == "true" {
		f.Shallow = true
	}
	if f.Base == "" {
		return
	}
	remote := f.Remote
	if remote == "" {
		remote = baseRemote(ctx, root, f.Base)
	}
	if c, err := git(ctx, root, "rev-parse", "--verify", "-q", "refs/remotes/"+remote+"/"+f.Base+"^{commit}"); err == nil {
		f.Ref, f.Commit = remote+"/"+f.Base, c
	} else if c, err := git(ctx, root, "rev-parse", "--verify", "-q", "refs/heads/"+f.Base+"^{commit}"); err == nil {
		f.Ref, f.Commit = f.Base, c
		return
	} else {
		return
	}
	if localBranch(ctx, root, f.Base) {
		if n, err := git(ctx, root, "rev-list", "--count", "refs/heads/"+f.Base+".."+f.Commit); err == nil {
			f.Behind, _ = strconv.Atoi(n)
		}
	}
}

// ReadBase is Refresh without the fetch: the base branch of values read
// at the refs of root as they are, for a step that only reads, such as
// status.
func ReadBase(ctx context.Context, root string, values map[string]string) Freshness {
	base := strings.TrimSpace(values[baseBranchKey])
	if base == "" {
		base, _ = liveBase(ctx, root, "", values)
	}
	f := Freshness{Base: base}
	f.read(ctx, root)
	return f
}

// baseRemote is the remote that holds base: the one branch.<base>.remote
// names, else origin, else the only remote of root.
func baseRemote(ctx context.Context, root, base string) string {
	if base != "" {
		if r, err := git(ctx, root, "config", "--get", "branch."+base+".remote"); err == nil && r != "" && r != "." {
			return r
		}
	}
	remotes := remoteNames(ctx, root)
	if len(remotes) == 1 {
		return remotes[0]
	}
	return "origin"
}

func remoteNames(ctx context.Context, root string) []string {
	out, err := git(ctx, root, "remote")
	if err != nil {
		return nil
	}
	return strings.Fields(out)
}

func hasRemote(ctx context.Context, root, remote string) bool {
	return slices.Contains(remoteNames(ctx, root), remote)
}

// fetchHeadTime is when root's FETCH_HEAD was last written, zero when it
// never was.
func fetchHeadTime(ctx context.Context, root string) time.Time {
	p, err := git(ctx, root, "rev-parse", "--git-path", "FETCH_HEAD")
	if err != nil {
		return time.Time{}
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	info, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// fetch runs git fetch of remote with its tags in root, failing rather
// than prompting for a password, within FetchTimeout. Its error is the
// first line git printed, or the timeout.
func fetch(ctx context.Context, root, remote string) error {
	cctx, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", "-C", root, "fetch", "--quiet", "--tags", "--no-recurse-submodules", remote)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=")
	cmd.Stdin = nil
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("timed out after %s", FetchTimeout)
	}
	return errors.New(fetchReason(string(out), err))
}

// fetchReason is the line of git's output that says why a fetch failed.
func fetchReason(out string, err error) string {
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "fatal:") || strings.HasPrefix(line, "error:") {
			return clip(oneLine(line), 200)
		}
	}
	return firstLine(out, err)
}

// MergeBase is the merge base of HEAD of root and f's base ref: the
// commit the adoption builds on, "" when there is none, such as in a
// shallow clone that lacks it.
func (f Freshness) MergeBase(ctx context.Context, root string) string {
	if f.Commit == "" {
		return ""
	}
	mb, _ := git(ctx, root, "merge-base", "HEAD", f.Commit)
	return mb
}

// Steps of an adoption whose base commit the decision log keeps.
const (
	stepAudit  = "adoption audit started"
	stepApply  = "adoption decisions applied"
	stepFinish = "adopted as a live project"
)

// baseMark is the part of a decision entry that records the base commit
// at a step: where the base's ref pointed.
func baseMark(f Freshness) string {
	if f.Commit == "" {
		return ""
	}
	return fmt.Sprintf(" (base %s at %s)", f.Ref, shortSHA(f.Commit))
}

var baseMarkRe = regexp.MustCompile(`^(` + stepAudit + `|` + stepApply + `|` + stepFinish + `)\b[^(]*\(base (\S+) at ([0-9a-f]{7,40})\)`)

// BaseSeen is the base commit a step of the adoption recorded.
type BaseSeen struct {
	Step, Ref, Commit string
}

// lastBaseSeen is the base commit the latest of rec's adoption steps
// recorded in its decision log, zero when none did.
func lastBaseSeen(rec Record) BaseSeen {
	for _, d := range slices.Backward(rec.Decisions) {
		if m := baseMarkRe.FindStringSubmatch(d.Text); m != nil {
			return BaseSeen{Step: m[1], Ref: m[2], Commit: m[3]}
		}
	}
	return BaseSeen{}
}

// NoteAdoptionAudit records in the decision log of project name the base
// commit the adoption audit read, so later steps can say how far the
// repository moved since.
func NoteAdoptionAudit(s *state.Store, name string, f Freshness, now time.Time) error {
	if f.Commit == "" {
		return nil
	}
	_, err := Update(s, name, func(r *Record) error {
		r.Decisions = append(r.Decisions, Decision{At: stamp(now), Text: stepAudit + baseMark(f)})
		return nil
	})
	return err
}

// MovedSince says how many commits the base moved since the latest step
// of rec's adoption recorded it, with the step to take when it moved a
// lot; "" when it did not move or no step recorded it.
func MovedSince(ctx context.Context, root string, rec Record, f Freshness) string {
	seen := lastBaseSeen(rec)
	if seen.Commit == "" || f.Commit == "" || strings.HasPrefix(f.Commit, seen.Commit) {
		return ""
	}
	n, err := git(ctx, root, "rev-list", "--count", seen.Commit+".."+f.Commit)
	count, _ := strconv.Atoi(n)
	if err != nil || count == 0 {
		return ""
	}
	step := map[string]string{stepAudit: "adoption audit", stepApply: "adopt apply", stepFinish: "adopt finish"}[seen.Step]
	line := fmt.Sprintf("the repository moved %d commit(s) on %s since the %s at %s", count, f.Ref, step, seen.Commit)
	if count < MovedALot {
		return line
	}
	if rec.Live() {
		return line + fmt.Sprintf("; check the as-built description against it: hrk project adopt stale %s", rec.Name)
	}
	return line + fmt.Sprintf("; that is a lot: consider running the audit again (hrk project run %s --project %s) before the next step", AdoptAuditStage, rec.Name)
}
