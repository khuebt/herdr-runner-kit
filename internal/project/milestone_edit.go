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

// EditMilestone records the edit and its decision and commits the rendered
// records on the current branch of the project's main checkout.
func EditMilestone(ctx context.Context, s *state.Store, p state.Project, e MilestoneEdit) (string, error) {
	if !slices.Contains([]string{"add", "move", "patch"}, e.Action) {
		return "", errors.New("milestone edit must be add, move or patch")
	}
	unlock, err := s.LockProject(p.Name, "milestone")
	if err != nil {
		return "", err
	}
	defer unlock()
	unlockCheckout, err := s.LockProject(p.Name, "checkout")
	if err != nil {
		return "", err
	}
	defer unlockCheckout()
	rec, err := Load(s, p.Name)
	if err != nil {
		return "", err
	}
	if err := refuseLive(rec, "milestone "+e.Action); err != nil {
		return "", err
	}
	e.Title = oneLine(e.Title)
	if err := checkCommittable(map[string]string{"--title": e.Title, "--tag": e.Tag}); err != nil {
		return "", err
	}
	if (e.Tag != "" && !validBranch(e.Tag)) || (e.Action == "patch" && e.Tag == "") {
		return "", errors.New("give a valid --tag such as v0.6.1")
	}
	paths, err := committedKitPaths(ctx, p.Path, RenderedPaths, false)
	if err != nil {
		return "", err
	}
	paths, err = writable(p.Path, paths)
	if err != nil {
		return "", err
	}
	if err := checkRenderedChanges(ctx, p.Path, paths); err != nil {
		return "", err
	}
	_, processCommitted, err := committedFile(ctx, p.Path, ProcessPath)
	if err != nil {
		return "", err
	}
	processDirty := false
	if processCommitted {
		processDirty, err = uncommitted(ctx, p.Path, ProcessPath)
		if err != nil {
			return "", err
		}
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
	msg := ticketMessage(ctx, p.Path, e.ID, "docs(project): "+e.Action+" milestone "+e.ID)
	commit, err := commitRenderedWith(ctx, s, p, msg, paths, change, branchHint{slug: "roadmap", records: true})
	if errors.Is(err, errUnchangedRecord) {
		return "", nil
	}
	if err == nil || commit != "" || !applied {
		return commit, err
	}
	var refused *commitError
	if errors.As(err, &refused) {
		err = fmt.Errorf("commit failed: %s", refused.reason)
	}
	if processCommitted && !processDirty {
		paths = append(paths, ProcessPath)
	}
	if cmd, restoreErr := restoreHead(ctx, p.Path, paths); restoreErr != nil {
		return "", fmt.Errorf("%w; restoring the files failed (%v); restore them with %s", err, restoreErr, cmd)
	}
	return "", fmt.Errorf("%w; fix the cause and retry the milestone edit", err)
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
	if e.Tag != "" {
		for _, m := range rec.Milestones {
			if e.Tag == m.Tag || slices.Contains(m.Patches, e.Tag) || (m.ID != e.ID && e.Tag == m.PlannedTag) {
				return "", fmt.Errorf("tag %s is already recorded for milestone %s", e.Tag, m.ID)
			}
		}
	}
	if e.Action == "patch" {
		m := &rec.Milestones[i]
		if m.Status != MilestoneDone {
			return "", fmt.Errorf("milestone %s is %s; patches can only be recorded for done milestones", m.ID, m.Status)
		}
		m.Patches = append(m.Patches, e.Tag)
		return fmt.Sprintf("Recorded patch %s for %s.", e.Tag, m.ID), nil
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
	text := fmt.Sprintf("Added %s after %s", e.ID, e.After)
	if e.Action == "move" {
		text = fmt.Sprintf("Moved %s after %s", e.ID, e.After)
	}
	if e.Tag != "" {
		text += " with planned tag " + e.Tag
	}
	return text + ".", nil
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
