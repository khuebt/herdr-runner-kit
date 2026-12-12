package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Paths of the files the kit renders, relative to the repository root. The
// batched commit stages nothing else.
const (
	SnapshotPath  = "handbook/product/project.md"
	DecisionsPath = "handbook/product/decisions.md"
	BacklogPath   = "handbook/product/backlog.md"
	RoadmapPath   = "handbook/product/roadmap.md"
)

// RenderedPaths lists every rendered file, in commit order.
var RenderedPaths = []string{SnapshotPath, DecisionsPath, BacklogPath, RoadmapPath}

// header identifies files the records commit may regenerate.
const (
	header          = "<!-- Generated from the project record. Do not edit by hand. -->\n"
	generatedMarker = "Generated from the project record"
	// legacyHeader is the stable part of the header releases before 0.22.0
	// wrote into rendered files; the next render replaces it with header.
	legacyHeader = "<!-- written by herdr-runner-kit from its project record"
)

// generated reports whether data carries a header the kit wrote: the
// current marker, the earlier rendered-file header or the earlier process
// standard header.
func generated(data []byte) bool {
	return bytes.Contains(data, []byte(generatedMarker)) ||
		bytes.Contains(data, []byte(legacyHeader)) ||
		bytes.Contains(data, []byte(legacyProcessLines[0][0]))
}

// writable keeps existing files without a generated header out of writes,
// staging and rollback. The snapshot's marker follows its YAML front matter.
func writable(root string, paths []string) ([]string, error) {
	var allowed []string
	for _, rel := range paths {
		data, err := readRendered(root, rel)
		switch {
		case errors.Is(err, os.ErrNotExist), err == nil && generated(data):
			allowed = append(allowed, rel)
			continue
		case err != nil && !errors.Is(err, errRenderNotRegular):
			return nil, fmt.Errorf("read %s: %w", rel, err)
		}
		fmt.Fprintf(noKeyOut, "warning: %s carries no %q header or is not a regular file; left unchanged and out of the records commit\n", rel, generatedMarker)
	}
	return allowed, nil
}

// Render returns the content of the rendered file at path, one of
// RenderedPaths.
func Render(rec Record, path string) ([]byte, error) {
	return renderRecordFile(rec, path, nil)
}

func renderRecordFile(rec Record, path string, cards map[string]string) ([]byte, error) {
	rec = neutralRecord(rec)
	switch path {
	case SnapshotPath:
		return renderSnapshot(rec)
	case DecisionsPath:
		return renderDecisions(rec), nil
	case BacklogPath:
		return renderBacklog(rec, cards), nil
	case RoadmapPath:
		return renderRoadmap(rec), nil
	}
	return nil, fmt.Errorf("%s is not a file the kit renders", path)
}

// remoteTimeout bounds the local git call that reads a reference's origin.
const remoteTimeout = 5 * time.Second

// PortableReference is the reference repository in a form that is the same
// on every machine, for the files committed to the repository: a URL
// without credentials, a local path as its origin URL when it has one, else
// as its folder name. The kit's own record keeps the path as given.
func PortableReference(ref string) string {
	switch {
	case ref == "":
		return ""
	case isURL(ref):
		return RedactURL(ref)
	case !filepath.IsAbs(ref):
		return ref // already a bare name, as an earlier snapshot rendered it
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	defer cancel()
	if remote, err := git(ctx, ref, "remote", "get-url", "origin"); err == nil && remote != "" {
		return RedactURL(remote)
	}
	return filepath.Base(ref)
}

// renderSnapshot writes the whole record as front matter, which
// ParseSnapshot reads back, followed by a generated summary.
func renderSnapshot(rec Record) ([]byte, error) {
	rec.ManifestVersion = ManifestVersion
	rec.ReferenceRepo = PortableReference(rec.ReferenceRepo)
	if rec.Live() {
		// A live project neither tags milestones nor names a type it never
		// set; ParseSnapshot fills the defaults back.
		rec.TagFormat = ""
		if rec.Type == "unknown" {
			rec.Type = ""
		}
	}
	var b bytes.Buffer
	b.WriteString("---\n")
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(rec); err != nil {
		return nil, fmt.Errorf("encode project snapshot: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encode project snapshot: %w", err)
	}
	b.WriteString("---\n\n")
	b.WriteString(header)
	fmt.Fprintf(&b, "\n# %s\n\n", rec.Name)
	if rec.Type != "" {
		fmt.Fprintf(&b, "- Type: %s\n", rec.Type)
	}
	fmt.Fprintf(&b, "- Track: %s\n", rec.Track)
	if rec.ReferenceRepo != "" {
		fmt.Fprintf(&b, "- Reference: %s\n", oneLine(rec.ReferenceRepo))
	}
	if rec.Live() {
		// A live project has no gates or milestones to speak of.
		fmt.Fprintf(&b, "- Mode: live, adopted at %s on %s\n", shortSHA(rec.Adoption.Commit), day(rec.Adoption.At))
		for _, in := range rec.Initiatives {
			fmt.Fprintf(&b, "- Initiative %s (%s): %s", in.Slug, in.Epic, gateLine(in.Gate))
			if in.Reapproval.Needed {
				fmt.Fprintf(&b, "; re-approval needed: %s", orDash(oneLine(in.Reapproval.Reason)))
			}
			if !in.Closed.IsZero() {
				fmt.Fprintf(&b, "; closed %s", day(in.Closed))
			}
			b.WriteString("\n")
		}
	} else {
		fmt.Fprintf(&b, "- Spec gate: %s\n- Pack gate: %s\n", gateLine(rec.Gates.Spec), gateLine(rec.Gates.Pack))
		if rec.Reapproval.Needed {
			fmt.Fprintf(&b, "- Re-approval needed: %s\n", orDash(oneLine(rec.Reapproval.Reason)))
		}
		if m := currentMilestone(rec); m != nil {
			fmt.Fprintf(&b, "- Milestone: %s %s (%s)\n", m.ID, oneLine(m.Title), orDash(m.Status))
		}
	}
	if g := rec.Graduated; g != nil {
		fmt.Fprintf(&b, "- Graduated: %s %s\n", day(g.At), g.Tag)
	}
	writeGaps(&b, rec.Adoption)
	writeChanges(&b, rec.Changes)
	writeDependencies(&b, rec.Dependencies)
	fmt.Fprintf(&b, "\nSee [roadmap](roadmap.md), [decisions](decisions.md) and [backlog](backlog.md).\n")
	return b.Bytes(), nil
}

func renderDecisions(rec Record) []byte {
	var b bytes.Buffer
	b.WriteString(header)
	b.WriteString("\n# Decisions\n\n")
	if len(rec.Decisions) == 0 {
		b.WriteString("None yet.\n")
	}
	for _, d := range rec.Decisions {
		fmt.Fprintf(&b, "- %s: %s\n", day(d.At), oneLine(d.Text))
	}
	return b.Bytes()
}

// renderBacklog lists the backlog's ideas. A live project, or one with
// requests, first gets a table of its requests, sorted by key, with each
// key linking to its card, and its ideas under their own heading.
func renderBacklog(rec Record, cards map[string]string) []byte {
	var b bytes.Buffer
	b.WriteString(header)
	b.WriteString("\n# Backlog\n\n")
	if rec.Live() || len(rec.Requests) > 0 {
		writeRequests(&b, rec, cards)
		b.WriteString("\n## Ideas\n\n")
	}
	if len(rec.Backlog) == 0 {
		b.WriteString("Empty.\n")
	}
	for _, it := range rec.Backlog {
		fmt.Fprintf(&b, "- %s [%s] %s", it.ID, orDash(it.Status), oneLine(it.Text))
		if it.To != "" {
			fmt.Fprintf(&b, " (to %s)", it.To)
		}
		b.WriteString("\n")
	}
	return b.Bytes()
}

// writeRequests writes the table of rec's requests. Released names the
// version and day release notes released a request in.
func writeRequests(b *bytes.Buffer, rec Record, cards map[string]string) {
	b.WriteString("## Requests\n\n")
	if len(rec.Requests) == 0 {
		b.WriteString("None yet.\n")
		return
	}
	released := releases(rec)
	b.WriteString("| Key | Title | Class | Status | Source | Opened | Released |\n|---|---|---|---|---|---|---|\n")
	for _, q := range sortedRequests(rec.Requests) {
		rel := orDash(released[q.Key])
		if rel == "-" && q.Status == RequestReleased {
			rel = "yes"
		}
		opened := "-"
		if !q.Opened.IsZero() {
			opened = day(q.Opened)
		}
		card := firstOf(cards[q.Key], (RequestLayout{}).RequestCardPath(q.Key))
		link, _ := filepath.Rel(filepath.Dir(BacklogPath), card)
		parts := strings.Split(filepath.ToSlash(link), "/")
		for i, part := range parts {
			parts[i] = strings.ReplaceAll(url.PathEscape(part), "&", "%26")
		}
		target := strings.Join(parts, "/")
		fmt.Fprintf(b, "| [%s](%s) | %s | %s | %s | %s | %s | %s |\n", q.Key, target,
			cell(orDash(q.Title)), orDash(q.Class), q.Status, cell(orDash(q.Source)), opened, rel)
	}
}

// writeChanges lists the change requests and their files.
// writeGaps lists the gaps of the adoption audit with their decisions.
func writeGaps(b *bytes.Buffer, a *Adoption) {
	if a == nil || len(a.Gaps) == 0 {
		return
	}
	b.WriteString("\n## Adoption gaps\n\n")
	for _, g := range a.Gaps {
		fmt.Fprintf(b, "- %s %s: %s", g.ID, oneLine(g.Area), orDash(g.Choice))
		if g.Choice == "" {
			b.WriteString(" (undecided)")
		}
		if g.Value != "" && g.Choice != "" {
			fmt.Fprintf(b, ", %s", oneLine(g.Value))
		}
		b.WriteString("\n")
	}
}

func writeChanges(b *bytes.Buffer, changes []Change) {
	if len(changes) == 0 {
		return
	}
	b.WriteString("\n## Change requests\n\n")
	for _, c := range changes {
		fmt.Fprintf(b, "- %s [%s] %s", c.ID, orDash(c.Status), oneLine(c.Title))
		var notes []string
		if c.Class != "" {
			notes = append(notes, c.Class)
		}
		if c.Blocking {
			notes = append(notes, "blocking")
		}
		if c.Milestone != "" {
			notes = append(notes, c.Milestone)
		}
		if len(notes) > 0 {
			fmt.Fprintf(b, " (%s)", strings.Join(notes, ", "))
		}
		if c.Path != "" {
			fmt.Fprintf(b, ", see %s", c.Path)
		}
		b.WriteString("\n")
	}
}

// writeDependencies lists the dependencies. Where a secret is kept stays
// in the front matter only.
func writeDependencies(b *bytes.Buffer, deps []Dependency) {
	if len(deps) == 0 {
		return
	}
	b.WriteString("\n## Dependencies\n\n")
	for _, d := range deps {
		fmt.Fprintf(b, "- %s [%s] %s", d.ID, orDash(d.Status), oneLine(d.Name))
		if d.Owner != "" {
			fmt.Fprintf(b, ", owner %s", oneLine(d.Owner))
		}
		if d.Milestone != "" {
			fmt.Fprintf(b, ", needed by %s", d.Milestone)
		}
		if d.Workaround != "" {
			fmt.Fprintf(b, "; workaround: %s", oneLine(d.Workaround))
		}
		b.WriteString("\n")
	}
}

func renderRoadmap(rec Record) []byte {
	var b bytes.Buffer
	b.WriteString(header)
	b.WriteString("\n# Roadmap\n")
	if len(rec.Milestones) == 0 {
		b.WriteString("\nNo milestones yet.\n")
	}
	for _, m := range rec.Milestones {
		fmt.Fprintf(&b, "\n## %s %s\n\n", m.ID, oneLine(m.Title))
		fmt.Fprintf(&b, "- Status: %s\n", orDash(m.Status))
		for _, f := range []struct {
			label string
			at    time.Time
		}{{"Planned", m.Planned}, {"Started", m.Started}, {"Closed", m.Closed}} {
			if !f.at.IsZero() {
				fmt.Fprintf(&b, "- %s: %s\n", f.label, day(f.at))
			}
		}
		if m.Branch != "" {
			fmt.Fprintf(&b, "- Branch: %s\n", m.Branch)
		}
		if m.Tag != "" {
			fmt.Fprintf(&b, "- Tag: %s\n", m.Tag)
		} else if m.PlannedTag != "" {
			fmt.Fprintf(&b, "- Planned tag: %s\n", m.PlannedTag)
		}
		for _, tag := range m.Patches {
			fmt.Fprintf(&b, "- Patch: %s\n", tag)
		}
		if len(m.Features) > 0 {
			b.WriteString("\nFeatures:\n\n")
		}
		for _, f := range m.Features {
			fmt.Fprintf(&b, "- %s %s", f.ID, oneLine(f.Title))
			if len(f.DependsOn) > 0 {
				fmt.Fprintf(&b, " (after %s)", strings.Join(f.DependsOn, ", "))
			}
			b.WriteString("\n")
		}
	}
	return b.Bytes()
}

// currentMilestone is the first milestone not done, else the last one.
func currentMilestone(rec Record) *Milestone {
	for i := range rec.Milestones {
		if rec.Milestones[i].Status != "done" {
			return &rec.Milestones[i]
		}
	}
	if n := len(rec.Milestones); n > 0 {
		return &rec.Milestones[n-1]
	}
	return nil
}

func gateLine(g Gate) string {
	status := g.Status
	switch {
	case status == "" && g.Waived:
		status = "waived"
	case status == "":
		return GateOpen
	}
	parts := []string{status}
	if g.Version != "" {
		parts = append(parts, g.Version)
	}
	if g.By != "" {
		parts = append(parts, "by "+oneLine(g.By))
	}
	if !g.At.IsZero() {
		parts = append(parts, "on "+day(g.At))
	}
	if g.Waived && g.Status != "" {
		parts = append(parts, "(waived)")
	}
	return strings.Join(parts, " ")
}

// day formats a time as its date in the zone it was recorded in: the
// user's local date, the same on every machine that renders the snapshot.
func day(t time.Time) string { return t.Format(time.DateOnly) }

// stamp is the time a record keeps: t in the zone it was taken in, the
// user's local zone, so its date is the local date, without the monotonic
// clock reading.
func stamp(t time.Time) time.Time { return t.Round(0) }

// oneLine keeps a record text on one markdown line.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
