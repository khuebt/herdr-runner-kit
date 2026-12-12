package project

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/state"
)

// MilestoneEdit changes the roadmap or records a patch that was already released.
type MilestoneEdit struct {
	Action, ID, Title, After, Tag string
}

// MilestoneEdited reports whether an edit changed the record and produced a commit.
type MilestoneEdited struct {
	Commit  string
	Updated bool
}

// EditMilestone records the edit and its decision and commits the rendered
// records on the current branch of the project's main checkout.
func EditMilestone(ctx context.Context, s *state.Store, p state.Project, e MilestoneEdit) (MilestoneEdited, error) {
	if !slices.Contains([]string{"add", "move", "patch"}, e.Action) {
		return MilestoneEdited{}, errors.New("milestone edit must be add, move or patch")
	}
	unlock, err := s.LockProject(p.Name, "milestone")
	if err != nil {
		return MilestoneEdited{}, err
	}
	defer unlock()
	unlockCheckout, err := s.LockProject(p.Name, "checkout")
	if err != nil {
		return MilestoneEdited{}, err
	}
	defer unlockCheckout()
	rec, err := Load(s, p.Name)
	if err != nil {
		return MilestoneEdited{}, err
	}
	if err := refuseLive(rec, "milestone "+e.Action); err != nil {
		return MilestoneEdited{}, err
	}
	e.Title = oneLine(e.Title)
	if err := checkCommittable(map[string]string{"--title": e.Title, "--tag": e.Tag}); err != nil {
		return MilestoneEdited{}, err
	}
	if (e.Tag != "" && !validBranch(e.Tag)) || (e.Action == "patch" && e.Tag == "") {
		return MilestoneEdited{}, errors.New("give a valid --tag such as v0.6.1")
	}
	paths, err := committedKitPaths(ctx, p.Path, RenderedPaths, false)
	if err != nil {
		return MilestoneEdited{}, err
	}
	paths, err = writable(p.Path, paths)
	if err != nil {
		return MilestoneEdited{}, err
	}
	if err := checkRenderedChanges(ctx, p.Path, paths); err != nil {
		return MilestoneEdited{}, err
	}
	now := stamp(time.Now())
	applied := false
	change := func(rec *Record) error {
		text, err := applyMilestoneEdit(rec, e)
		if err != nil {
			return err
		}
		rec.Decisions = append(rec.Decisions, Decision{At: now, Text: text})
		applied = true
		return nil
	}
	if len(paths) == 0 {
		if err := checkCheckout(ctx, s, p); err != nil {
			return MilestoneEdited{}, err
		}
		_, err := Update(s, p.Name, change)
		if errors.Is(err, errUnchangedRecord) {
			return MilestoneEdited{}, nil
		}
		return MilestoneEdited{Updated: err == nil}, err
	}
	_, processCommitted, err := committedFile(ctx, p.Path, ProcessPath)
	if err != nil {
		return MilestoneEdited{}, err
	}
	processDirty := false
	if processCommitted {
		processDirty, err = uncommitted(ctx, p.Path, ProcessPath)
		if err != nil {
			return MilestoneEdited{}, err
		}
	}
	msg := ticketMessage(ctx, p.Path, e.ID, "docs(project): "+e.Action+" milestone "+e.ID)
	commit, err := commitRenderedWith(ctx, s, p, msg, paths, change, branchHint{slug: "roadmap", records: true})
	if errors.Is(err, errUnchangedRecord) {
		return MilestoneEdited{}, nil
	}
	if err == nil || commit != "" || !applied {
		return MilestoneEdited{Commit: commit, Updated: err == nil && applied}, err
	}
	var refused *commitError
	if errors.As(err, &refused) {
		err = fmt.Errorf("commit failed: %s", refused.reason)
	}
	if processCommitted && !processDirty {
		paths = append(paths, ProcessPath)
	}
	if cmd, restoreErr := restoreHead(ctx, p.Path, paths); restoreErr != nil {
		return MilestoneEdited{}, fmt.Errorf("%w; restoring the files failed (%v); restore them with %s", err, restoreErr, cmd)
	}
	return MilestoneEdited{}, fmt.Errorf("%w; fix the cause and retry the milestone edit", err)
}

func applyMilestoneEdit(rec *Record, e MilestoneEdit) (string, error) {
	i := slices.IndexFunc(rec.Milestones, func(m Milestone) bool { return m.ID == e.ID })
	if e.Action == "add" {
		switch {
		case i >= 0:
			return "", fmt.Errorf("milestone %s already exists", e.ID)
		case !milestoneNumber.MatchString(e.ID) || e.ID == ScaffoldMilestone:
			return "", errors.New("give a new milestone ID such as M8; M0 is reserved for the scaffold")
		case e.Title == "":
			return "", errors.New("give the new milestone a --title")
		}
	} else if i < 0 {
		_, err := findMilestone(*rec, e.ID)
		return "", err
	}
	if e.Action == "patch" {
		m := &rec.Milestones[i]
		if m.Status != MilestoneDone {
			return "", fmt.Errorf("milestone %s is %s; patches can only be recorded for done milestones", m.ID, m.Status)
		}
		if err := checkMilestoneEditTag(*rec, e); err != nil {
			return "", err
		}
		m.Patches = append(m.Patches, e.Tag)
		return fmt.Sprintf("Recorded patch %s for %s.", e.Tag, m.ID), nil
	}
	if e.Action == "move" && e.After == "" && e.Tag != "" {
		m := &rec.Milestones[i]
		if m.Status == MilestoneDone {
			return "", fmt.Errorf("milestone %s is done and its release tag cannot be changed", m.ID)
		}
		if err := checkMilestoneEditTag(*rec, e); err != nil {
			return "", err
		}
		if m.PlannedTag == e.Tag {
			return "", errUnchangedRecord
		}
		m.PlannedTag = e.Tag
		return fmt.Sprintf("Set the planned tag for %s to %s.", m.ID, e.Tag), nil
	}
	if e.ID == e.After {
		return "", fmt.Errorf("milestone %s cannot follow itself", e.ID)
	}
	if e.After == "" {
		return "", errors.New("give an existing milestone with --after")
	}
	after, err := findMilestone(*rec, e.After)
	if err != nil {
		return "", fmt.Errorf("--after: %w", err)
	}
	m := Milestone{ID: e.ID, Title: e.Title, Status: MilestonePlanned}
	if i >= 0 {
		m = rec.Milestones[i]
		if m.Status != MilestonePlanned || m.ID == ScaffoldMilestone {
			return "", fmt.Errorf("milestone %s is %s; only planned milestones after the scaffold can move", m.ID, m.Status)
		}
		if i == after+1 && (e.Tag == "" || e.Tag == m.PlannedTag) {
			if err := checkMilestoneEditTag(*rec, e); err != nil {
				return "", err
			}
			return "", errUnchangedRecord
		}
		rec.Milestones = slices.Delete(rec.Milestones, i, i+1)
		if i < after {
			after--
		}
	}
	if e.Tag != "" {
		m.PlannedTag = e.Tag
	}
	rec.Milestones = slices.Insert(rec.Milestones, after+1, m)
	if err := checkMilestoneList(rec.Milestones); err != nil {
		return "", fmt.Errorf("cannot %s %s after %s: %w", e.Action, e.ID, e.After, err)
	}
	if e.Action == "move" {
		if err := checkMilestoneOrder(rec.Milestones); err != nil {
			return "", err
		}
	}
	if err := checkMilestoneEditTag(*rec, e); err != nil {
		return "", err
	}
	text := fmt.Sprintf("Added %s after %s", e.ID, e.After)
	if e.Action == "move" {
		text = fmt.Sprintf("Moved %s after %s", e.ID, e.After)
	}
	if e.Tag != "" {
		text += " with planned tag " + e.Tag
	}
	return text + ".", nil
}

func checkMilestoneEditTag(rec Record, e MilestoneEdit) error {
	if e.Tag == "" {
		return nil
	}
	for i, m := range rec.Milestones {
		if slices.Contains(m.Patches, e.Tag) || (m.ID == e.ID && e.Action == "patch" && e.Tag == m.Tag) {
			return fmt.Errorf("tag %s is already recorded for milestone %s", e.Tag, m.ID)
		}
		if m.ID == e.ID {
			continue
		}
		tag, err := effectiveMilestoneTag(rec, i)
		if err != nil {
			return err
		}
		if e.Tag == tag {
			return fmt.Errorf("tag %s is already reserved for milestone %s", e.Tag, m.ID)
		}
	}
	return nil
}

func checkMilestoneOrder(milestones []Milestone) error {
	where := map[string]int{}
	for i, m := range milestones {
		for _, f := range m.Features {
			where[f.ID] = i
		}
	}
	for i, m := range milestones {
		for _, f := range m.Features {
			for _, parent := range f.DependsOn {
				if j := where[parent]; j > i {
					return fmt.Errorf("cannot reorder milestones: %s (%s) depends on %s (%s), which would be later", f.ID, m.ID, parent, milestones[j].ID)
				}
			}
		}
	}
	return nil
}
