package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	renderKit  = "kit"
	renderHand = "hand"
	renderOff  = "off"
)

func renderKey(rel string) string {
	return "render." + strings.TrimSuffix(filepath.Base(rel), ".md")
}

func checkRenderOwner(key, owner string) error {
	switch owner {
	case "", renderKit, renderHand, renderOff:
		return nil
	default:
		return fmt.Errorf("%s: want kit, hand or off", key)
	}
}

func renderOwner(values map[string]string, rel string, live bool) string {
	if owner := values[renderKey(rel)]; owner != "" && owner != renderKit {
		return owner
	}
	if live && rel == RoadmapPath {
		return renderOff
	}
	return renderKit
}

func kitPaths(values map[string]string, paths []string, live bool) ([]string, error) {
	var owned []string
	for _, rel := range paths {
		key := renderKey(rel)
		if err := checkRenderOwner(key, values[key]); err != nil {
			return nil, err
		}
		if renderOwner(values, rel, live) == renderKit {
			owned = append(owned, rel)
		}
	}
	return owned, nil
}

func committedKitPaths(ctx context.Context, root string, paths []string, live bool) ([]string, error) {
	values, err := committedRenderValues(ctx, root)
	if err != nil {
		return nil, err
	}
	return kitPaths(values, paths, live)
}

func committedRenderValues(ctx context.Context, root string) (map[string]string, error) {
	values, err := CommittedProcess(ctx, root)
	if errors.Is(err, errNoFrontMatter) {
		// Earlier projects could keep a prose process standard with no settings.
		return nil, nil
	}
	return values, err
}

// HandRenderDifferences checks hand-owned records in the working tree.
func HandRenderDifferences(ctx context.Context, root string, rec Record) ([]string, error) {
	return renderDifferences(ctx, root, rec, false)
}

// RenderDifferences checks kit-owned and hand-owned records in the working tree.
func RenderDifferences(ctx context.Context, root string, rec Record) ([]string, error) {
	return renderDifferences(ctx, root, rec, true)
}

func renderDifferences(ctx context.Context, root string, rec Record, includeKit bool) ([]string, error) {
	values, err := committedRenderValues(ctx, root)
	if err != nil {
		return nil, err
	}
	var differences []string
	for _, rel := range RenderedPaths {
		key := renderKey(rel)
		if err := checkRenderOwner(key, values[key]); err != nil {
			return differences, err
		}
		owner := renderOwner(values, rel, rec.Live())
		if owner == renderOff || (owner == renderKit && !includeKit) {
			continue
		}
		data, err := readRendered(root, rel)
		switch {
		case errors.Is(err, os.ErrNotExist):
			differences = append(differences, rel+": file is missing")
			continue
		case err != nil:
			differences = append(differences, rel+": "+err.Error())
			continue
		}
		if owner == renderKit {
			if !generated(data) {
				differences = append(differences, rel+": missing generated marker")
				continue
			}
			want, err := Render(rec, rel)
			if err != nil {
				return differences, err
			}
			if !bytes.Equal(want, data) {
				differences = append(differences, fmt.Sprintf("%s: content differs from the project record starting at line %d", rel, firstRenderDifference(want, data)))
			}
			continue
		}
		for _, difference := range handDifferences(rec, rel, data) {
			differences = append(differences, rel+": "+difference)
		}
	}
	return differences, nil
}

func firstRenderDifference(want, got []byte) int {
	line := 1
	for i := range min(len(want), len(got)) {
		if want[i] != got[i] {
			break
		}
		if want[i] == '\n' {
			line++
		}
	}
	return line
}

var errRenderNotRegular = errors.New("path is not a regular file")

func readRendered(root, rel string) ([]byte, error) {
	full := filepath.Join(root, rel)
	info, err := os.Lstat(full)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errRenderNotRegular
	}
	return os.ReadFile(full)
}

var renderName = regexp.MustCompile(`[\pL\pN_]+(?:[-./+][\pL\pN_]+)*`)

func handDifferences(rec Record, rel string, data []byte) []string {
	if rel == SnapshotPath {
		actual, err := ParseSnapshot(data)
		if err != nil {
			return []string{"expected project record YAML front matter"}
		}
		want, err := Render(rec, rel)
		got, gotErr := Render(actual, rel)
		if err != nil || gotErr != nil || !bytes.Equal(got, want) {
			return []string{"project record in front matter differs"}
		}
		return nil
	}
	body := oneLine(string(data))
	names := map[string]bool{}
	for _, word := range renderName.FindAllString(body, -1) {
		names[word] = true
	}
	var differences []string
	switch rel {
	case DecisionsPath:
		for i, decision := range neutralRecord(rec).Decisions {
			if !strings.Contains(body, oneLine(decision.Text)) {
				differences = append(differences, fmt.Sprintf("missing decision %d (%s)", i+1, day(decision.At)))
			}
		}
	case BacklogPath:
		for _, request := range sortedRequests(rec.Requests) {
			if !names[request.Key] {
				differences = append(differences, "missing request "+request.Key)
			}
		}
		for _, item := range rec.Backlog {
			if !names[item.ID] {
				differences = append(differences, "missing backlog item "+item.ID)
			}
		}
	case RoadmapPath:
		for _, milestone := range rec.Milestones {
			if !names[milestone.ID] {
				differences = append(differences, "missing milestone "+milestone.ID)
				continue
			}
			for _, patch := range milestone.Patches {
				if !names[patch] {
					differences = append(differences, "missing patch "+patch+" for milestone "+milestone.ID)
				}
			}
		}
	}
	return differences
}
