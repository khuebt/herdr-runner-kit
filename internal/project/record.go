// Package project keeps the record of a project the kit drives: its typed
// record in kit state, the snapshot rendered into its repository, and the
// batched commit that writes that snapshot.
package project

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/khuebt/herdr-runner-kit/internal/fsutil"
	"github.com/khuebt/herdr-runner-kit/internal/state"
)

// ManifestVersion is the record schema this binary writes; it reads every
// version up to it. Version 2 added the gate's content id and the change
// request's file, which a version 1 reader refuses as unknown fields, so
// that reader is told to upgrade instead. Version 3 added the team size,
// version 4 the handbook layout the project adopted, version 5 the live
// mode and the adoption of an already-live repository, version 6 the gaps
// the adoption audit found and the user's decision on each, version 7 the
// requests of a live project, version 8 its initiatives and their gates,
// version 9 the day an initiative was closed, and version 10 milestone
// release targets and patch tags.
const ManifestVersion = 10

// Record defaults.
const (
	DefaultTagFormat       = "v0.{N}.0"
	DefaultParallelWarning = 3
)

// Project types and tracks.
var (
	Types  = []string{"ui", "cli", "api", "library", "unknown"}
	Tracks = []string{"lite", "standard"}
)

// ErrNoRecord is returned when the kit holds no record for a project.
var ErrNoRecord = errors.New("no project record")

// Record is everything the kit knows about one project. The kit's copy in
// state is the source of truth between commits; the repository holds the
// snapshot rendered at each commit point.
type Record struct {
	ManifestVersion int    `json:"manifestVersion" yaml:"manifestVersion"`
	Name            string `json:"name" yaml:"name"`
	Type            string `json:"type" yaml:"type,omitempty"`
	Track           string `json:"track" yaml:"track"`
	// Team is the team size the process checklist scales with: solo,
	// small or large; "" until the user names it.
	Team string `json:"team,omitempty" yaml:"team,omitempty"`
	// Handbook is the version of the standard handbook layout the project
	// adopted, 0 when it has not: a record older than version 4 reads as
	// not adopted, so a running project adopts it only by opting in.
	Handbook int `json:"handbook,omitempty" yaml:"handbook,omitempty"`
	// Mode is ModeLive once an already-live repository was adopted, ""
	// for a project the kit discovers from a brief. A live project has no
	// spec or pack to approve: its repository's docs stand in for them.
	Mode string `json:"mode,omitempty" yaml:"mode,omitempty"`
	// Adoption records the adoption of an already-live repository: the
	// audit's gaps and their decisions while it is under way, then the
	// commit and time it went live. nil when no adoption started.
	Adoption        *Adoption     `json:"adoption,omitempty" yaml:"adoption,omitempty"`
	ReferenceRepo   string        `json:"referenceRepo,omitempty" yaml:"referenceRepo,omitempty"`
	TagFormat       string        `json:"tagFormat" yaml:"tagFormat,omitempty"`
	ParallelWarning int           `json:"parallelWarning" yaml:"parallelWarning"`
	Share           Share         `json:"share" yaml:"share"`
	Gates           Gates         `json:"gates" yaml:"gates"`
	Reapproval      Reapproval    `json:"reapproval" yaml:"reapproval"`
	Milestones      []Milestone   `json:"milestones,omitempty" yaml:"milestones,omitempty"`
	Changes         []Change      `json:"changes,omitempty" yaml:"changes,omitempty"`
	Backlog         []BacklogItem `json:"backlog,omitempty" yaml:"backlog,omitempty"`
	Dependencies    []Dependency  `json:"dependencies,omitempty" yaml:"dependencies,omitempty"`
	Decisions       []Decision    `json:"decisions,omitempty" yaml:"decisions,omitempty"`
	Graduated       *Graduated    `json:"graduated,omitempty" yaml:"graduated,omitempty"`
	// Requests is the request ledger of a live project, by ticket key.
	Requests []Request `json:"requests,omitempty" yaml:"requests,omitempty"`
	// Initiatives are the large pieces of work of a live project, each
	// approved through its own delta pack, by slug.
	Initiatives []Initiative `json:"initiatives,omitempty" yaml:"initiatives,omitempty"`
	// Pending counts the changes made since the snapshot was last
	// committed. It lives only in kit state.
	Pending int `json:"pending,omitempty" yaml:"-"`
	// clipped counts the decision entries Load shortened, which the next
	// save writes.
	clipped int
}

// Share holds the user's opt-ins to share work outside the machine.
type Share struct {
	Stitch       bool `json:"stitch" yaml:"stitch"`
	LavishHosted bool `json:"lavishHosted" yaml:"lavishHosted"`
}

// Gates are the two approvals a project passes.
type Gates struct {
	Spec Gate `json:"spec" yaml:"spec"`
	Pack Gate `json:"pack" yaml:"pack"`
}

// Gate is the outcome of one approval.
type Gate struct {
	Status  string    `json:"status,omitempty" yaml:"status,omitempty"`
	Version string    `json:"version,omitempty" yaml:"version,omitempty"`
	By      string    `json:"by,omitempty" yaml:"by,omitempty"`
	At      time.Time `json:"at,omitzero" yaml:"at,omitempty"`
	Note    string    `json:"note,omitempty" yaml:"note,omitempty"`
	Waived  bool      `json:"waived,omitempty" yaml:"waived,omitempty"`
	// Content is the git object id of the decided version: the blob of
	// the spec file or the tree of the pack folder. The outcome holds
	// only while that version's committed content is unchanged.
	Content string `json:"content,omitempty" yaml:"content,omitempty"`
}

// Reapproval is set when a change of scope needs the pack approved again.
type Reapproval struct {
	Needed bool   `json:"needed" yaml:"needed"`
	Reason string `json:"reason,omitempty" yaml:"reason,omitempty"`
}

// Milestone is one release-sized step of the roadmap.
type Milestone struct {
	ID      string    `json:"id" yaml:"id"`
	Title   string    `json:"title" yaml:"title"`
	Status  string    `json:"status,omitempty" yaml:"status,omitempty"`
	Planned time.Time `json:"planned,omitzero" yaml:"planned,omitempty"`
	Started time.Time `json:"started,omitzero" yaml:"started,omitempty"`
	Closed  time.Time `json:"closed,omitzero" yaml:"closed,omitempty"`
	Tag     string    `json:"tag,omitempty" yaml:"tag,omitempty"`
	// PlannedTag overrides TagFormat when this milestone is finished.
	PlannedTag string    `json:"plannedTag,omitempty" yaml:"plannedTag,omitempty"`
	Patches    []string  `json:"patches,omitempty" yaml:"patches,omitempty"`
	Branch     string    `json:"branch,omitempty" yaml:"branch,omitempty"`
	Features   []Feature `json:"features,omitempty" yaml:"features,omitempty"`
	// Released holds the git blob id of the release notes each done of
	// the milestone found merged, oldest first, so the release merged
	// before a reopen is never taken for a new one.
	Released []string `json:"released,omitempty" yaml:"released,omitempty"`
	// RoadmapUpdate is the git blob id of the roadmap update the last
	// done found, so a later done imports only a new one.
	RoadmapUpdate string `json:"roadmapUpdate,omitempty" yaml:"roadmapUpdate,omitempty"`
}

// Feature is one unit of a milestone.
type Feature struct {
	ID        string   `json:"id" yaml:"id"`
	Title     string   `json:"title" yaml:"title"`
	DependsOn []string `json:"dependsOn,omitempty" yaml:"dependsOn,omitempty"`
}

// Change is a change request against the approved scope.
type Change struct {
	ID        string    `json:"id" yaml:"id"`
	Title     string    `json:"title" yaml:"title"`
	Class     string    `json:"class,omitempty" yaml:"class,omitempty"`
	Status    string    `json:"status,omitempty" yaml:"status,omitempty"`
	Blocking  bool      `json:"blocking,omitempty" yaml:"blocking,omitempty"`
	Milestone string    `json:"milestone,omitempty" yaml:"milestone,omitempty"`
	At        time.Time `json:"at,omitzero" yaml:"at,omitempty"`
	// Path is the CR file, relative to the repository root.
	Path string `json:"path,omitempty" yaml:"path,omitempty"`
	// Task is the impact runner that writes the file. Task ids are local
	// to this machine, so it lives only in kit state.
	Task string `json:"task,omitempty" yaml:"-"`
}

// BacklogItem is an idea kept for later.
type BacklogItem struct {
	ID     string    `json:"id" yaml:"id"`
	Text   string    `json:"text" yaml:"text"`
	At     time.Time `json:"at,omitzero" yaml:"at,omitempty"`
	Status string    `json:"status,omitempty" yaml:"status,omitempty"`
	To     string    `json:"to,omitempty" yaml:"to,omitempty"`
}

// Dependency is something outside the project the work waits on. Secrets
// are never stored: SecretLocation only says where one is kept.
type Dependency struct {
	ID             string `json:"id" yaml:"id"`
	Name           string `json:"name" yaml:"name"`
	Owner          string `json:"owner,omitempty" yaml:"owner,omitempty"`
	Status         string `json:"status,omitempty" yaml:"status,omitempty"`
	Milestone      string `json:"milestone,omitempty" yaml:"milestone,omitempty"`
	Workaround     string `json:"workaround,omitempty" yaml:"workaround,omitempty"`
	SecretLocation string `json:"secretLocation,omitempty" yaml:"secretLocation,omitempty"`
}

// Decision is one dated entry of the decision log.
type Decision struct {
	At   time.Time `json:"at" yaml:"at"`
	Text string    `json:"text" yaml:"text"`
}

// Graduated is set once the project left the kit's lifecycle.
type Graduated struct {
	At     time.Time `json:"at" yaml:"at"`
	Tag    string    `json:"tag,omitempty" yaml:"tag,omitempty"`
	Export string    `json:"export,omitempty" yaml:"export,omitempty"`
}

// ModeLive marks a project adopted from an already-live repository.
const ModeLive = "live"

// Adoption is the adoption of an already-live repository: the gaps its
// audit found, with the user's decision on each, and once it went live the
// commit at HEAD of its main checkout and the time. A field added here or
// to Gap later needs a new manifest version, so an older binary asks for
// an upgrade instead of failing on an unknown field.
type Adoption struct {
	Commit string    `json:"commit,omitempty" yaml:"commit,omitempty"`
	At     time.Time `json:"at,omitzero" yaml:"at,omitempty"`
	// Imported is when the audit's gaps were last imported.
	Imported time.Time `json:"imported,omitzero" yaml:"imported,omitempty"`
	// AuditTask is the adopt-audit task whose gaps file was imported last,
	// and AuditReport the time of its done report then, "" and zero for a
	// file from no audit task. A later report of that task, or a newer
	// audit task, is not imported yet. Task ids are local to this
	// machine, so both live only in kit state.
	AuditTask   string    `json:"auditTask,omitempty" yaml:"-"`
	AuditReport time.Time `json:"auditReport,omitzero" yaml:"-"`
	Gaps        []Gap     `json:"gaps,omitempty" yaml:"gaps,omitempty"`
	// Checks are the repository's own quick checks the audit listed,
	// kept at import so finish runs what the user saw, never what the
	// out folder holds later. Commands of this machine's checkout, they
	// live only in kit state.
	Checks []AuditCheck `json:"checks,omitempty" yaml:"-"`
}

// Gap is one difference the adoption audit found between what a
// repository's docs say and what it does, with the options for it and,
// once decided, the user's choice and the value to record.
//
// The audit's own text (documented, actual, evidence and proposed) stays
// in the kit's record: the committed snapshot leaves it out, so its
// wording never reaches the repository, and a snapshot read back holds
// none, as one committed before may.
type Gap struct {
	ID          string   `json:"id" yaml:"id"`
	Area        string   `json:"area" yaml:"area"`
	Documented  string   `json:"documented" yaml:"documented,omitempty"`
	Actual      string   `json:"actual" yaml:"actual,omitempty"`
	Evidence    string   `json:"evidence" yaml:"evidence,omitempty"`
	Options     []string `json:"options" yaml:"options"`
	Recommended string   `json:"recommended" yaml:"recommended"`
	// Proposed is the audit's value for the recommended option, as the
	// gaps file gave it; a decision never changes it.
	Proposed string `json:"proposed,omitempty" yaml:"proposed,omitempty"`
	// Choice is the decided option, "" while the gap is undecided.
	Choice string `json:"choice,omitempty" yaml:"choice,omitempty"`
	// Value is what the decision records for the gap: "" while undecided,
	// for a skip, or when the decision gives nothing to record.
	Value string `json:"value,omitempty" yaml:"value,omitempty"`
	// Human marks a gap only the user decides: no accept-recommended
	// takes it.
	Human bool      `json:"human,omitempty" yaml:"human,omitempty"`
	At    time.Time `json:"at,omitzero" yaml:"at,omitempty"`
}

// Live reports whether the project was adopted from an already-live
// repository.
func (r Record) Live() bool { return r.Mode == ModeLive }

// NewRecord returns a fresh record for a project of unknown type on the
// standard track.
func NewRecord(name string) Record {
	return Record{
		ManifestVersion: ManifestVersion, Name: name, Type: "unknown", Track: "standard",
		TagFormat: DefaultTagFormat, ParallelWarning: DefaultParallelWarning,
	}
}

// Validate checks the fields every record must hold.
func (r *Record) Validate() error {
	if err := checkVersion(r.ManifestVersion); err != nil {
		return err
	}
	if err := state.CheckProjectName(r.Name); err != nil {
		return err
	}
	if !slices.Contains(Types, r.Type) {
		return fmt.Errorf("project type %q: want one of %v", r.Type, Types)
	}
	if !slices.Contains(Tracks, r.Track) {
		return fmt.Errorf("project track %q: want one of %v", r.Track, Tracks)
	}
	if err := CheckTeam(r.Team); err != nil {
		return err
	}
	if r.Handbook < 0 || r.Handbook > HandbookVersion {
		return fmt.Errorf("handbook layout version %d: want 0 to %d", r.Handbook, HandbookVersion)
	}
	if r.ParallelWarning < 0 {
		return fmt.Errorf("parallelWarning %d is negative", r.ParallelWarning)
	}
	if err := r.checkAdoption(); err != nil {
		return err
	}
	if err := checkRequests(r.Requests); err != nil {
		return err
	}
	if err := checkInitiatives(r.Initiatives); err != nil {
		return err
	}
	for name, g := range map[string]Gate{GateSpec: r.Gates.Spec, GatePack: r.Gates.Pack} {
		if g.Status != "" && !slices.Contains([]string{GateApproved, GateChangesRequested, GateRejected}, g.Status) {
			return fmt.Errorf("%s gate status %q: want %s, %s or %s", name, g.Status, GateApproved, GateChangesRequested, GateRejected)
		}
	}
	if r.Gates.Spec.Waived {
		return errors.New("the spec gate cannot be waived")
	}
	return checkMilestoneList(r.Milestones)
}

// checkAdoption checks the mode: a live project records the commit and
// time of its adoption, and a project that is not live may hold an
// adoption under way, with gaps but no commit or time yet. Its gaps must
// be well formed, and a live project's all decided.
func (r *Record) checkAdoption() error {
	a := r.Adoption
	switch r.Mode {
	case "":
		if a != nil && (a.Commit != "" || !a.At.IsZero()) {
			return errors.New("a project that is not live records no adoption commit or time")
		}
	case ModeLive:
		if a == nil || a.Commit == "" || a.At.IsZero() {
			return errors.New("a live project records the commit and time of its adoption")
		}
	default:
		return fmt.Errorf("project mode %q: want %q or none", r.Mode, ModeLive)
	}
	if a == nil {
		return nil
	}
	if err := checkGaps(a.Gaps, true); err != nil {
		return err
	}
	if open := UndecidedGaps(*r); r.Live() && len(open) > 0 {
		return fmt.Errorf("a live project has no undecided adoption gap, but %s is undecided", open[0].ID)
	}
	return nil
}

// checkMilestoneList checks the milestone rules a record must keep: each
// status is planned, in progress or done, at most one is in progress,
// every milestone before one in progress or done is done, and a feature
// id is in one milestone at most.
func checkMilestoneList(ms []Milestone) error {
	last, running := -1, ""
	where := map[string]string{}
	for i, m := range ms {
		if m.PlannedTag != "" && !validBranch(m.PlannedTag) {
			return fmt.Errorf("milestone %s has an invalid planned tag", m.ID)
		}
		for _, patch := range m.Patches {
			if !validBranch(patch) {
				return fmt.Errorf("milestone %s has an invalid patch tag", m.ID)
			}
		}
		switch m.Status {
		case MilestoneInProgress:
			if running != "" {
				return fmt.Errorf("milestones %s and %s are both in progress", running, m.ID)
			}
			running, last = m.ID, i
		case MilestoneDone:
			last = i
		case MilestonePlanned:
		default:
			return fmt.Errorf("milestone %s has status %q: want %s, %s or %s", m.ID, m.Status, MilestonePlanned, MilestoneInProgress, MilestoneDone)
		}
		for _, f := range m.Features {
			if first, ok := where[f.ID]; ok && first != m.ID {
				return fmt.Errorf("feature %s is in milestones %s and %s", f.ID, first, m.ID)
			}
			where[f.ID] = m.ID
		}
	}
	for _, m := range ms[:max(last, 0)] {
		if m.Status != MilestoneDone {
			return fmt.Errorf("milestone %s is %s, but %s after it is %s", m.ID, m.Status, ms[last].ID, ms[last].Status)
		}
	}
	return nil
}

func checkVersion(v int) error {
	switch {
	case v == 0:
		return errors.New("project record has no manifestVersion")
	case v > ManifestVersion:
		return fmt.Errorf("project record uses manifestVersion %d, newer than this binary supports (%d): upgrade herdr-runner-kit",
			v, ManifestVersion)
	case v < 0:
		return fmt.Errorf("invalid manifestVersion %d", v)
	}
	return nil
}

// ParseSnapshot reads the record from the front matter of a rendered
// project.md. Unknown fields are refused, and a newer manifest is refused
// before its fields are looked at.
func ParseSnapshot(data []byte) (Record, error) {
	front, err := frontMatter(data)
	if err != nil {
		return Record{}, err
	}
	var head struct {
		ManifestVersion int `yaml:"manifestVersion"`
	}
	if err := yaml.Unmarshal(front, &head); err != nil {
		return Record{}, fmt.Errorf("parse project snapshot: %w", err)
	}
	if err := checkVersion(head.ManifestVersion); err != nil {
		return Record{}, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(front))
	dec.KnownFields(true)
	var rec Record
	if err := dec.Decode(&rec); err != nil {
		return Record{}, fmt.Errorf("parse project snapshot: %w", err)
	}
	healMoved(rec.Milestones) // as Load does, for a snapshot an older kit rendered
	// A live project's snapshot leaves out the defaults it never uses.
	if rec.Type == "" {
		rec.Type = "unknown"
	}
	if rec.TagFormat == "" {
		rec.TagFormat = DefaultTagFormat
	}
	if err := rec.Validate(); err != nil {
		return Record{}, err
	}
	return rec, nil
}

// frontMatter returns the YAML between the opening "---" line and the next
// "---" line of a project snapshot.
func frontMatter(data []byte) ([]byte, error) {
	front, _, err := splitFrontMatter(data)
	if err != nil {
		return nil, fmt.Errorf("project snapshot %w", err)
	}
	return front, nil
}

var errNoFrontMatter = errors.New("has no front matter")

// splitFrontMatter returns the YAML between the opening "---" line and the
// next "---" line, and the text after it.
func splitFrontMatter(data []byte) (front, body []byte, err error) {
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	rest, ok := bytes.CutPrefix(data, []byte("---\n"))
	if !ok {
		return nil, nil, errNoFrontMatter
	}
	if bytes.HasPrefix(rest, []byte("---\n")) {
		return nil, nil, errors.New("has empty front matter")
	}
	front, body, ok = bytes.Cut(rest, []byte("\n---\n"))
	if !ok {
		return nil, nil, errors.New("front matter is not closed")
	}
	return append(front, '\n'), body, nil
}

func recordPath(s *state.Store, name string) string {
	return filepath.Join(s.ProjectDir(name), "record.json")
}

// Load reads the kit's record of a project.
func Load(s *state.Store, name string) (Record, error) {
	if err := state.CheckProjectName(name); err != nil {
		return Record{}, err
	}
	data, err := os.ReadFile(recordPath(s, name))
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, fmt.Errorf("%s: %w", name, ErrNoRecord)
	}
	if err != nil {
		return Record{}, fmt.Errorf("read project record: %w", err)
	}
	var head struct {
		ManifestVersion int `json:"manifestVersion"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return Record{}, fmt.Errorf("parse project record %s: %w", name, err)
	}
	if err := checkVersion(head.ManifestVersion); err != nil {
		return Record{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var rec Record
	if err := dec.Decode(&rec); err != nil {
		return Record{}, fmt.Errorf("parse project record %s: %w", name, err)
	}
	// Entries recorded before notes were bounded can be long; they are
	// shortened like new ones, as one more change for the next commit.
	for i, d := range rec.Decisions {
		if short := clip(d.Text, maxNote); short != d.Text {
			rec.Decisions[i].Text = short
			rec.clipped++
		}
	}
	if healed := healMoved(rec.Milestones); rec.clipped > 0 || healed > 0 {
		rec.Pending++
	}
	return rec, nil
}

// healMoved drops from each done milestone the features that a later
// milestone not done lists too: a roadmap update moved them there, and
// records written before done took the closing milestone's features from
// its update kept them in both. It returns how many it dropped.
func healMoved(ms []Milestone) int {
	dropped := 0
	for i := range ms {
		if ms[i].Status != MilestoneDone {
			continue
		}
		later := map[string]bool{}
		for _, m := range ms[i+1:] {
			if m.Status != MilestoneDone {
				for _, f := range m.Features {
					later[f.ID] = true
				}
			}
		}
		n := len(ms[i].Features)
		ms[i].Features = slices.DeleteFunc(ms[i].Features, func(f Feature) bool { return later[f.ID] })
		dropped += n - len(ms[i].Features)
	}
	return dropped
}

// Save writes the kit's record of a project, replacing any earlier one.
func Save(s *state.Store, rec Record) error {
	if err := rec.Validate(); err != nil {
		return err
	}
	unlock, err := s.LockProject(rec.Name, "record")
	if err != nil {
		return err
	}
	defer unlock()
	return write(s, rec)
}

// Update applies fn to the kit's record under its lock and saves it as one
// more change not yet committed. If fn returns an error, nothing is written.
func Update(s *state.Store, name string, fn func(*Record) error) (Record, error) {
	return update(s, name, func(rec *Record) error {
		if err := fn(rec); err != nil {
			return err
		}
		rec.Pending++
		return nil
	})
}

func update(s *state.Store, name string, fn func(*Record) error) (Record, error) {
	unlock, err := s.LockProject(name, "record")
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	rec, err := Load(s, name)
	if err != nil {
		return Record{}, err
	}
	if err := fn(&rec); err != nil {
		return Record{}, err
	}
	if rec.Name != name {
		return Record{}, fmt.Errorf("project record %s cannot be renamed to %s", name, rec.Name)
	}
	if err := rec.Validate(); err != nil {
		return Record{}, err
	}
	return rec, write(s, rec)
}

func write(s *state.Store, rec Record) error {
	rec.ManifestVersion = ManifestVersion
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("encode project record: %w", err)
	}
	if err := fsutil.WriteFileAtomic(recordPath(s, rec.Name), append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write project record: %w", err)
	}
	return nil
}

// same reports whether a and b record the same values. It compares their
// JSON, since a time read back from the record is not == to the one written.
func same(a, b any) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ja, jb)
}

// undoOwn takes back a failed command's write to a list of the record: cur
// is the list now, wrote what the command left it as, before what it was.
// An item still as the command wrote it goes back to before, or goes away
// when the command added it; an item the command removed comes back where
// it was. An item another command changed or added since is kept as it is,
// and the ids of the changed ones are returned.
func undoOwn[T any](cur, before, wrote []T, id func(T) string) (out []T, kept []string) {
	find := func(list []T, key string) (T, bool) {
		i := slices.IndexFunc(list, func(x T) bool { return id(x) == key })
		if i < 0 {
			var zero T
			return zero, false
		}
		return list[i], true
	}
	for _, x := range cur {
		w, ours := find(wrote, id(x))
		switch b, existed := find(before, id(x)); {
		case !ours:
			out = append(out, x) // another command added it
		case !same(x, w):
			out, kept = append(out, x), append(kept, id(x))
		case existed:
			out = append(out, b)
		}
	}
	for i, b := range before {
		_, ours := find(wrote, id(b))
		if _, there := find(out, id(b)); !ours && !there {
			out = slices.Insert(out, min(i, len(out)), b)
		}
	}
	return out, kept
}
